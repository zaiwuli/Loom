package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/links"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

const (
	offlineBatchSize        = 10
	offlineDateFoldersKVKey = "offline_date_folders"
	maxOfflineDateFolderMap = 256
)

var reDateFolderName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// offlineSubmitOps abstracts the subset of *p115.Client used during offline submission and retry.
type offlineSubmitOps interface {
	EnsureFolder(ctx context.Context, parentCID, name string) (string, error)
	SubmitOffline(ctx context.Context, links []string, targetCID string) error
	DirectoryBreadcrumbs(ctx context.Context, cid string) ([]p115.PathSegment, error)
	InvalidateDirCache(cids ...string)
}

func isDateFolderName(name string) bool {
	name = strings.TrimSpace(name)
	if !reDateFolderName.MatchString(name) {
		return false
	}
	_, err := time.Parse("2006-01-02", name)
	return err == nil
}

func (s *Server) getOfflineSubmitOps() offlineSubmitOps {
	if s.offlineSubmitOverride != nil {
		return s.offlineSubmitOverride
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.client == nil {
		return nil
	}
	return s.client
}

func (s *Server) offlineDateDirEnabled() bool {
	s.mu.RLock()
	v := s.p115.OfflineDateDir
	s.mu.RUnlock()
	return v == nil || *v
}

func (s *Server) nowOfflineTime() time.Time {
	if s.offlineDateNow != nil {
		return s.offlineDateNow()
	}
	return time.Now()
}

func (s *Server) ensureOfflineDateFoldersLoadedLocked(ctx context.Context) {
	if s.offlineDateLoaded {
		return
	}
	m := make(map[string]string)
	_, _ = s.store.GetJSON(ctx, offlineDateFoldersKVKey, &m)
	if m == nil {
		m = make(map[string]string)
	}
	s.offlineDateFolders = m
	s.offlineDateLoaded = true
}

func (s *Server) lookupOfflineDateFolder(ctx context.Context, cid string) (string, bool) {
	cid = strings.TrimSpace(cid)
	if cid == "" || cid == "0" {
		return "", false
	}
	s.offlineDateMu.Lock()
	defer s.offlineDateMu.Unlock()
	s.ensureOfflineDateFoldersLoadedLocked(ctx)
	d, ok := s.offlineDateFolders[cid]
	return d, ok && d != ""
}

func (s *Server) rememberOfflineDateFolder(ctx context.Context, cid, dateLabel string) {
	cid = strings.TrimSpace(cid)
	dateLabel = strings.TrimSpace(dateLabel)
	if cid == "" || cid == "0" || dateLabel == "" {
		return
	}
	s.offlineDateMu.Lock()
	s.ensureOfflineDateFoldersLoadedLocked(ctx)
	if prev, ok := s.offlineDateFolders[cid]; ok && prev == dateLabel {
		s.offlineDateMu.Unlock()
		return
	}
	s.offlineDateFolders[cid] = dateLabel
	if len(s.offlineDateFolders) > maxOfflineDateFolderMap {
		type entry struct {
			cid  string
			date string
		}
		all := make([]entry, 0, len(s.offlineDateFolders))
		for k, v := range s.offlineDateFolders {
			all = append(all, entry{cid: k, date: v})
		}
		sort.Slice(all, func(i, j int) bool {
			if all[i].date != all[j].date {
				return all[i].date < all[j].date
			}
			return all[i].cid < all[j].cid
		})
		for _, e := range all[:len(all)-maxOfflineDateFolderMap] {
			delete(s.offlineDateFolders, e.cid)
		}
	}
	snapshot := make(map[string]string, len(s.offlineDateFolders))
	for k, v := range s.offlineDateFolders {
		snapshot[k] = v
	}
	s.offlineDateMu.Unlock()
	_ = s.store.SetJSON(ctx, offlineDateFoldersKVKey, snapshot)
}

// resolveOfflineDeliveryCID resolves the actual 115 CID to deliver offline downloads into.
// When offline_date_dir is enabled (default), it ensures a YYYY-MM-DD subfolder under baseCID,
// while guarding against double-nesting (e.g. YYYY-MM-DD/YYYY-MM-DD) on retry/resume or when
// the caller already selected a date folder.
func (s *Server) resolveOfflineDeliveryCID(ctx context.Context, ops offlineSubmitOps, baseCID string) (deliveryCID string, dateLabel string, err error) {
	baseCID = strings.TrimSpace(baseCID)
	if baseCID == "" {
		baseCID = "0"
	}
	if !s.offlineDateDirEnabled() || ops == nil {
		return baseCID, "", nil
	}

	// Layer 1: already a known date folder created/resolved by Loom (0 API calls).
	if knownDate, ok := s.lookupOfflineDateFolder(ctx, baseCID); ok {
		return baseCID, knownDate, nil
	}

	// Layer 2: if baseCID is a custom folder (not root / default OfflineCID / CloudRootCID),
	// check its folder name via cached or remote breadcrumbs so we never nest inside an existing YYYY-MM-DD dir.
	s.mu.RLock()
	defaultOfflineCID := strings.TrimSpace(s.p115.OfflineCID)
	defaultRootCID := strings.TrimSpace(s.p115.CloudRootCID)
	s.mu.RUnlock()

	if baseCID != "0" && baseCID != defaultOfflineCID && baseCID != defaultRootCID {
		var crumbs []p115.PathSegment
		cacheHit := false
		now := time.Now()
		s.cidMetaMu.Lock()
		if s.cidMetaCache != nil {
			if ent, ok := s.cidMetaCache[baseCID]; ok && now.Before(ent.expiresAt) {
				cacheHit = true
				if !ent.negative {
					crumbs = append([]p115.PathSegment(nil), ent.breadcrumbs...)
				}
			}
		}
		s.cidMetaMu.Unlock()

		if !cacheHit {
			if gerr := s.gateway.Acquire(ctx, p115.P1ActiveTask); gerr != nil {
				return "", "", gerr
			}
			fetched, berr := ops.DirectoryBreadcrumbs(ctx, baseCID)
			if berr != nil {
				if p115.IsFatalRiskError(berr) {
					return "", "", berr
				}
			} else if len(fetched) > 0 {
				crumbs = fetched
				pathParts := make([]string, 0, len(fetched))
				for _, seg := range fetched {
					if seg.CID != "0" {
						pathParts = append(pathParts, seg.Name)
					}
				}
				s.cidMetaMu.Lock()
				if s.cidMetaCache == nil {
					s.cidMetaCache = make(map[string]cachedCIDMeta)
				}
				s.cidMetaCache[baseCID] = cachedCIDMeta{
					path:        pathParts,
					breadcrumbs: append([]p115.PathSegment(nil), fetched...),
					expiresAt:   time.Now().Add(30 * time.Minute),
				}
				s.cidMetaMu.Unlock()
			}
		}
		if len(crumbs) > 0 {
			lastName := strings.TrimSpace(crumbs[len(crumbs)-1].Name)
			if isDateFolderName(lastName) {
				s.rememberOfflineDateFolder(ctx, baseCID, lastName)
				return baseCID, lastName, nil
			}
		}
	}

	// Layer 3: ensure today's YYYY-MM-DD subfolder under baseCID.
	today := s.nowOfflineTime().Format("2006-01-02")
	if gerr := s.gateway.Acquire(ctx, p115.P1ActiveTask); gerr != nil {
		return "", "", gerr
	}
	dateCID, derr := ops.EnsureFolder(ctx, baseCID, today)
	if derr != nil {
		return "", "", derr
	}
	dateCID = strings.TrimSpace(dateCID)
	if dateCID == "" {
		return "", "", fmt.Errorf("创建离线日期目录 %s 返回空 CID", today)
	}
	ops.InvalidateDirCache(baseCID, dateCID)
	s.rememberOfflineDateFolder(ctx, dateCID, today)
	return dateCID, today, nil
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListTasks(r.Context(), 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}
	sortedMap := s.loadSorterSortedMap(r.Context())
	type taskWithSort struct {
		storage.Task
		SorterSorted   bool   `json:"sorter_sorted,omitempty"`
		SorterSortedAt string `json:"sorter_sorted_at,omitempty"`
		// Sortable reports whether the Sorter deep link can resolve this
		// task: cloud tasks carry a target CID, local extracts carry the
		// aliased output ref in Detail ("输出：media:/...").
		Sortable bool `json:"sortable,omitempty"`
	}
	out := make([]taskWithSort, 0, len(items))
	for _, it := range items {
		row := taskWithSort{Task: it}
		if meta, ok := sortedMap[strconv.FormatInt(it.ID, 10)]; ok {
			row.SorterSorted = true
			row.SorterSortedAt = meta.SortedAt
		}
		target := strings.TrimSpace(it.TargetCID)
		row.Sortable = it.Status == "done" &&
			((target != "" && target != "0") || extractLocalOutputAlias(it.Detail) != "")
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleSubmitMagnets(w http.ResponseWriter, r *http.Request) {
	idempKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idempKey) > 256 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "提交标识过长（上限 256 字节）"})
		return
	}

	rawText := ""
	reqTargetCID := strings.TrimSpace(r.URL.Query().Get("target_cid"))
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	switch {
	case strings.Contains(ct, "multipart/form-data"):
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "解析上传表单失败"})
			return
		}
		if v := strings.TrimSpace(r.FormValue("target_cid")); v != "" {
			reqTargetCID = v
		}
		var parts []string
		for _, k := range []string{"text", "urls", "url", "links"} {
			if v := strings.TrimSpace(r.FormValue(k)); v != "" {
				parts = append(parts, v)
			}
		}
		if r.MultipartForm != nil {
			for _, fhs := range r.MultipartForm.File {
				for _, fh := range fhs {
					f, err := fh.Open()
					if err != nil {
						continue
					}
					data, _ := io.ReadAll(io.LimitReader(f, 2<<20))
					f.Close()
					if strings.HasSuffix(strings.ToLower(fh.Filename), ".torrent") {
						if mag, _, _, err := links.TorrentToMagnet(data); err == nil && mag != "" {
							parts = append(parts, mag)
						}
					} else {
						parts = append(parts, string(data))
					}
				}
			}
		}
		rawText = strings.Join(parts, "\n")
	case strings.Contains(ct, "application/x-www-form-urlencoded"), strings.Contains(ct, "text/plain"):
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "请使用 application/json 或 multipart/form-data 提交离线任务"})
		return
	default:
		var req struct {
			Text      string   `json:"text"`
			URL       string   `json:"url"`
			URLs      []string `json:"urls"`
			Links     []string `json:"links"`
			TargetCID string   `json:"target_cid"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
			return
		}
		if strings.TrimSpace(req.TargetCID) != "" {
			reqTargetCID = strings.TrimSpace(req.TargetCID)
		}
		var parts []string
		if req.Text != "" {
			parts = append(parts, req.Text)
		}
		if req.URL != "" {
			parts = append(parts, req.URL)
		}
		parts = append(parts, req.URLs...)
		parts = append(parts, req.Links...)
		rawText = strings.Join(parts, "\n")
	}

	requestHash := sha256.Sum256([]byte(reqTargetCID + "\x00" + rawText))
	cacheKey := ""
	if idempKey != "" {
		keyHash := sha256.Sum256([]byte(idempKey))
		cacheKey = hex.EncodeToString(keyHash[:])
	}
	respPayload, err := s.idemp.Do(r.Context(), cacheKey, hex.EncodeToString(requestHash[:]), s.store, func() (map[string]any, error) {
		return s.submitOfflineLinks(r.Context(), rawText, reqTargetCID)
	})
	if errors.Is(err, errIdempotencyKeyReuse) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "同一提交标识已用于不同内容，请重新提交"})
		return
	}
	if errors.Is(err, errIdempotencyBusy) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "提交处理中请求过多，请稍后重试"})
		return
	}
	if errors.Is(err, errIdempotencyCacheRead) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "读取提交状态失败，请稍后重试"})
		return
	}
	if errors.Is(err, errIdempotencyStore) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "保存提交状态失败，请稍后重试"})
		return
	}
	if errors.Is(err, errIdempotencyInProgress) || errors.Is(err, errIdempotencyUncertain) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "请求处理中，请稍后用相同提交标识重试"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": humanizeError(err)})
		return
	}
	writeJSON(w, http.StatusOK, respPayload)
}

func (s *Server) submitOfflineLinks(ctx context.Context, rawText, reqTargetCID string) (map[string]any, error) {
	extracted, parseErrs, err := links.Extract(rawText)
	if err != nil || len(extracted) == 0 {
		return nil, fmt.Errorf("未识别到有效的磁力链、电驴或下载链接")
	}

	ops := s.getOfflineSubmitOps()
	s.mu.RLock()
	defaultCID := strings.TrimSpace(s.p115.OfflineCID)
	if defaultCID == "" {
		defaultCID = s.p115.CloudRootCID
	}
	s.mu.RUnlock()

	baseCID := strings.TrimSpace(reqTargetCID)
	if baseCID == "" {
		baseCID = strings.TrimSpace(defaultCID)
	}
	if baseCID == "" {
		baseCID = "0"
	}

	created := make([]storage.Task, 0, len(extracted))
	skipped := 0
	toSubmit := make([]storage.Task, 0, len(extracted))
	seen := make(map[string]bool, len(extracted))

	for _, lk := range extracted {
		ident := lk.InfoHash
		if ident == "" {
			ident = lk.Identity
		}
		if ident != "" && seen[ident] {
			skipped++
			continue
		}
		if ident != "" {
			seen[ident] = true
			existing, findErr := s.store.FindActiveTaskByIdentity(ctx, ident)
			if findErr == nil && existing != nil {
				skipped++
				continue
			}
		}

		title := strings.TrimSpace(lk.Name)
		if title == "" {
			title = lk.Original
			if len(title) > 80 {
				title = title[:80] + "…"
			}
		}

		status := "queued"
		detail := "已加入离线队列"
		if ops == nil {
			status = "paused"
			detail = "尚未配置 115 Cookie，配置后可点击续跑提交离线"
		}

		t, createErr := s.store.CreateTask(ctx, storage.Task{
			Kind:      lk.Kind,
			SourceURI: lk.Original,
			Identity:  ident,
			Title:     title,
			Status:    status,
			Stage:     "offline_submit",
			Detail:    detail,
			TargetCID: baseCID,
		})
		if createErr != nil {
			// Concurrent duplicate hit on partial unique index counts as skipped.
			if strings.Contains(strings.ToLower(createErr.Error()), "unique") {
				skipped++
			}
			continue
		}
		created = append(created, t)
		if ops != nil {
			toSubmit = append(toSubmit, t)
		}
	}

	// 115 SubmitOffline enforces a strict 10-link batch limit; chunk cleanly.
	submitted := 0
	deliveryCID := baseCID
	dateLabel := ""
	if ops != nil && len(toSubmit) > 0 {
		resolvedCID, resolvedDate, derr := s.resolveOfflineDeliveryCID(ctx, ops, baseCID)
		if derr != nil {
			status := "failed"
			detail := humanizeErrorText("创建离线日期目录失败：" + derr.Error())
			if errors.Is(derr, p115.ErrCooldownActive) {
				status = "paused"
				detail = humanizeErrorText("网关冷却中，请稍后点击续跑：" + derr.Error())
			} else if p115.IsFatalRiskError(derr) {
				status = "paused"
				detail = "115 触发防风控保护，已暂停离线提交"
			}
			for _, t := range toSubmit {
				_ = s.store.UpdateTaskStatus(ctx, t.ID, status, "offline_submit", detail)
			}
		} else {
			deliveryCID = resolvedCID
			dateLabel = resolvedDate
			if deliveryCID != baseCID {
				for i := range toSubmit {
					_ = s.store.UpdateTaskTargetCID(ctx, toSubmit[i].ID, deliveryCID)
					toSubmit[i].TargetCID = deliveryCID
				}
			}
			runningDetail := "已提交至 115 云端离线，等待拉取状态"
			if dateLabel != "" {
				runningDetail = fmt.Sprintf("已提交至 115 云端离线（%s 日期目录），等待拉取状态", dateLabel)
			}
			for start := 0; start < len(toSubmit); start += offlineBatchSize {
				end := start + offlineBatchSize
				if end > len(toSubmit) {
					end = len(toSubmit)
				}
				batch := toSubmit[start:end]
				rawLinks := make([]string, 0, len(batch))
				for _, t := range batch {
					rawLinks = append(rawLinks, t.SourceURI)
				}
				if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
					for _, t := range toSubmit[start:] {
						_ = s.store.UpdateTaskStatus(ctx, t.ID, "paused", "offline_submit", humanizeErrorText("网关冷却中，请稍后点击续跑："+err.Error()))
					}
					break
				}
				if err := ops.SubmitOffline(ctx, rawLinks, deliveryCID); err != nil {
					for _, t := range batch {
						_ = s.store.UpdateTaskStatus(ctx, t.ID, "failed", "offline_submit", humanizeErrorText("115 离线提交失败："+err.Error()))
					}
					if p115.IsFatalRiskError(err) {
						for _, t := range toSubmit[end:] {
							_ = s.store.UpdateTaskStatus(ctx, t.ID, "paused", "offline_submit", "115 触发防风控保护，已暂停剩余提交")
						}
						break
					}
					continue
				}
				submitted += len(batch)
				for _, t := range batch {
					_ = s.store.UpdateTaskStatus(ctx, t.ID, "running", "offline_poll", runningDetail)
				}
			}
		}
	}

	msg := fmt.Sprintf("导入 %d 条链接（提交 115：%d，重复跳过：%d）", len(created), submitted, skipped)
	if dateLabel != "" && submitted > 0 {
		msg = fmt.Sprintf("导入 %d 条链接至 %s 日期目录（提交 115：%d，重复跳过：%d）", len(created), dateLabel, submitted, skipped)
	}
	s.store.AppendLog(ctx, "tasks", "info", msg)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: msg})
	if len(created) > 0 {
		fields := []notifyField{
			{Label: "新增数量", Value: fmt.Sprintf("%d 条（提交 115：%d，重复跳过：%d）", len(created), submitted, skipped)},
			{Label: "首个任务", Value: created[0].Title, Code: true},
		}
		if dateLabel != "" {
			fields = append(fields, notifyField{Label: "日期目录", Value: dateLabel, Code: true})
		}
		s.notifyEventFields(ctx, "added", notifyMessage{
			Icon:   "📥",
			Title:  "已添加离线任务",
			Fields: fields,
		})
	}

	return map[string]any{
		"ok":           true,
		"created":      len(created),
		"submitted":    submitted,
		"skipped":      skipped,
		"parse_errors": len(parseErrs),
		"target_cid":   deliveryCID,
		"date_dir":     dateLabel,
	}, nil
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "任务编号无效"})
		return
	}
	t, err := s.store.GetTask(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "任务不存在"})
		return
	}
	ok, err := s.store.TransitionTaskStatus(r.Context(), id, []string{"queued", "running", "paused", "failed"}, "canceled", "canceled", "用户手动取消")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前任务状态不允许取消"})
		return
	}
	if fn, loaded := s.taskCancels.LoadAndDelete(id); loaded {
		if cancelFn, ok := fn.(context.CancelFunc); ok {
			cancelFn()
		}
	}
	s.cloudExtractParams.Delete(id)
	if t.Kind == "extract" {
		s.clearCloudExtractBackoff()
		s.wakeCloudExtractQueue()
	}
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 已取消", id)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResumeTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "任务编号无效"})
		return
	}
	t, err := s.store.GetTask(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "任务不存在"})
		return
	}
	if t.Kind == "extract" {
		if t.Stage == "cloud_extract_queue" || t.Stage == "extract_poll" {
			if s.cloudExtractSubmitter == nil {
				s.mu.RLock()
				client := s.client
				s.mu.RUnlock()
				if client == nil {
					writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie 后再重试"})
					return
				}
			}
			ok, err := s.store.RequeueCloudExtractTask(r.Context(), id, "用户手动重试，已重新加入 115 云端解压队列")
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
				return
			}
			if !ok {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "任务已在执行中或已结束，无需重复重试"})
				return
			}
			s.clearCloudExtractBackoff()
			s.wakeCloudExtractQueue()
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压任务 #%d 已重新加入队列", id)})
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queued": true})
			return
		}
		if t.Stage == "local_extract" && strings.HasPrefix(t.Identity, "p115_local:") {
			if t.Status != "failed" && t.Status != "paused" {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "任务已在执行中或已结束，无需重复重试"})
				return
			}
			parts := strings.Split(t.SourceURI, "|")
			pickcode := strings.TrimPrefix(t.Identity, "p115_local:")
			if len(parts) >= 1 && strings.TrimSpace(parts[0]) != "" {
				pickcode = strings.TrimSpace(parts[0])
			}
			var fid, srcCID string
			if len(parts) >= 2 {
				fid = strings.TrimSpace(parts[1])
			}
			if len(parts) >= 3 {
				srcCID = strings.TrimSpace(parts[2])
			}
			fileName := strings.TrimPrefix(strings.TrimSpace(t.Title), "本地 7z 兜底：")
			newTask, code, lerr := s.enqueueLocalExtractFrom115(r.Context(), localExtract115Params{
				Pickcode:  pickcode,
				FID:       fid,
				SourceCID: srcCID,
				FileName:  fileName,
				Trigger:   "manual_retry",
				Reason:    "用户手动重试本地 7zz 解压",
			})
			if lerr != nil {
				writeJSON(w, code, map[string]any{"error": humanizeError(lerr)})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": newTask.ID})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]any{"error": "该解压任务暂不支持直接续跑，请在解压中心重新提交"})
		return
	}
	if t.Kind != "magnet" && t.Kind != "ed2k" && t.Kind != "http" && t.Kind != "https" && t.Kind != "ftp" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "该类型任务暂不支持离线续跑"})
		return
	}

	ops := s.getOfflineSubmitOps()
	if ops == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie 后再续跑"})
		return
	}

	// Atomically claim paused/failed -> queued to prevent duplicate concurrent submissions.
	claimed, err := s.store.TransitionTaskStatus(r.Context(), id, []string{"paused", "failed"}, "queued", "offline_submit", "正在重新提交 115 离线...")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}
	if !claimed {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "任务已在执行中或已结束，无需重复续跑"})
		return
	}

	deliveryCID, dateLabel, derr := s.resolveOfflineDeliveryCID(r.Context(), ops, t.TargetCID)
	if derr != nil {
		if errors.Is(derr, p115.ErrCooldownActive) || p115.IsFatalRiskError(derr) {
			_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "paused", "offline_submit", humanizeErrorText("网关冷却或防风控保护中，请稍后重试："+derr.Error()))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": humanizeError(derr)})
			return
		}
		_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "failed", "offline_submit", humanizeErrorText("创建离线日期目录失败："+derr.Error()))
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeError(derr)})
		return
	}
	if deliveryCID != strings.TrimSpace(t.TargetCID) {
		_ = s.store.UpdateTaskTargetCID(r.Context(), id, deliveryCID)
	}

	if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
		_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "paused", "offline_submit", humanizeErrorText("网关冷却中，请稍后重试："+err.Error()))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": humanizeError(err)})
		return
	}
	if err := ops.SubmitOffline(r.Context(), []string{t.SourceURI}, deliveryCID); err != nil {
		_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "failed", "offline_submit", humanizeErrorText("续跑提交失败："+err.Error()))
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeError(err)})
		return
	}
	runningDetail := "已重新提交至 115 云端离线"
	if dateLabel != "" {
		runningDetail = fmt.Sprintf("已重新提交至 115 云端离线（%s 日期目录）", dateLabel)
	}
	_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "running", "offline_poll", runningDetail)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 已续跑提交", id)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "target_cid": deliveryCID, "date_dir": dateLabel})
}

func (s *Server) handleParseTorrent(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "种子文件超过 2 MiB 或格式无效"})
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请上传 .torrent 种子文件"})
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (2<<20)+1))
	if err != nil || len(raw) > (2<<20) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "种子文件过大（上限 2 MiB）"})
		return
	}
	magnet, name, infoHash, err := links.TorrentToMagnet(raw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": humanizeErrorText("解析种子失败：" + err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"magnet":    magnet,
		"name":      name,
		"info_hash": infoHash,
	})
}

func (s *Server) handleRetryFailedTasks(w http.ResponseWriter, r *http.Request) {
	retried, failed, statusCode, err := s.retryFailedTasks(r.Context())
	if err != nil {
		writeJSON(w, statusCode, map[string]any{"error": humanizeError(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "retried": retried, "failed": failed})
}

func (s *Server) retryFailedTasks(ctx context.Context) (retried int, failed int, statusCode int, err error) {
	ops := s.getOfflineSubmitOps()
	if ops == nil && s.cloudExtractSubmitter == nil {
		return 0, 0, http.StatusPreconditionFailed, fmt.Errorf("请先配置 115 Cookie")
	}
	items, err := s.store.ListRetryableTasks(ctx)
	if err != nil {
		return 0, 0, http.StatusInternalServerError, err
	}
	if len(items) == 0 {
		return 0, 0, http.StatusOK, nil
	}
	type resolvedOfflineDir struct {
		cid       string
		dateLabel string
	}
	resolvedCache := make(map[string]resolvedOfflineDir)
	requeuedCloud := false
	for _, t := range items {
		if t.Kind == "extract" {
			ok, rerr := s.store.RequeueCloudExtractTask(ctx, t.ID, "批量重试，已重新加入 115 云端解压队列")
			if rerr == nil && ok {
				retried++
				requeuedCloud = true
			}
			continue
		}
		if ops == nil {
			continue
		}
		claimed, cerr := s.store.TransitionTaskStatus(ctx, t.ID, []string{"failed", "paused"}, "queued", "offline_submit", "正在批量重试提交 115 离线...")
		if cerr != nil || !claimed {
			continue
		}
		baseCID := strings.TrimSpace(t.TargetCID)
		if baseCID == "" {
			baseCID = "0"
		}
		resolved, cached := resolvedCache[baseCID]
		if !cached {
			dcid, dlabel, derr := s.resolveOfflineDeliveryCID(ctx, ops, baseCID)
			if derr != nil {
				if errors.Is(derr, p115.ErrCooldownActive) || p115.IsFatalRiskError(derr) {
					_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "paused", "offline_submit", humanizeErrorText("网关冷却或防风控保护中："+derr.Error()))
					failed++
					break
				}
				_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "failed", "offline_submit", humanizeErrorText("创建离线日期目录失败："+derr.Error()))
				failed++
				continue
			}
			resolved = resolvedOfflineDir{cid: dcid, dateLabel: dlabel}
			resolvedCache[baseCID] = resolved
		}
		if resolved.cid != baseCID {
			_ = s.store.UpdateTaskTargetCID(ctx, t.ID, resolved.cid)
		}
		if gerr := s.gateway.Acquire(ctx, p115.P1ActiveTask); gerr != nil {
			_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "paused", "offline_submit", humanizeErrorText("网关冷却中："+gerr.Error()))
			failed++
			break
		}
		if serr := ops.SubmitOffline(ctx, []string{t.SourceURI}, resolved.cid); serr != nil {
			_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "failed", "offline_submit", humanizeErrorText("重试提交失败："+serr.Error()))
			failed++
			if p115.IsFatalRiskError(serr) {
				break
			}
			continue
		}
		runningDetail := "已重新提交至 115 云端离线"
		if resolved.dateLabel != "" {
			runningDetail = fmt.Sprintf("已重新提交至 115 云端离线（%s 日期目录）", resolved.dateLabel)
		}
		_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "running", "offline_poll", runningDetail)
		retried++
	}
	if requeuedCloud {
		s.clearCloudExtractBackoff()
		s.wakeCloudExtractQueue()
	}
	msg := fmt.Sprintf("批量重试完成：重新提交 %d 条，仍失败 %d 条", retried, failed)
	s.store.AppendLog(ctx, "tasks", "info", msg)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: msg})
	return retried, failed, http.StatusOK, nil
}

func (s *Server) handleClearTasks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope string `json:"scope"` // terminal | all
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req)
	scope := "terminal"
	if req.Scope == "all" {
		scope = "all"
	}
	if scope == "all" {
		s.taskCancels.Range(func(key, val any) bool {
			if fn, ok := val.(context.CancelFunc); ok {
				fn()
			}
			s.taskCancels.Delete(key)
			return true
		})
		s.cloudExtractParams.Range(func(key, _ any) bool {
			s.cloudExtractParams.Delete(key)
			return true
		})
		s.cloudExtractRetries.Range(func(key, _ any) bool {
			s.cloudExtractRetries.Delete(key)
			return true
		})
		s.clearCloudExtractBackoff()
	}
	deleted, err := s.store.ClearTasks(r.Context(), scope)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}
	msg := fmt.Sprintf("已清理 %d 条任务记录（范围：%s）", deleted, scope)
	s.store.AppendLog(r.Context(), "tasks", "info", msg)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: msg})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}
