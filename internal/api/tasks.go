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
	"strconv"
	"strings"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/links"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

const offlineBatchSize = 10

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListTasks(r.Context(), 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Idempotency-Key exceeds 256 bytes"})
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
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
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
		writeJSON(w, http.StatusConflict, map[string]any{"error": "Idempotency-Key was already used for a different request"})
		return
	}
	if errors.Is(err, errIdempotencyBusy) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "too many idempotent requests in progress"})
		return
	}
	if errors.Is(err, errIdempotencyCacheRead) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not read idempotency state"})
		return
	}
	if errors.Is(err, errIdempotencyStore) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not reserve idempotency key"})
		return
	}
	if errors.Is(err, errIdempotencyInProgress) || errors.Is(err, errIdempotencyUncertain) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "request outcome is still being resolved; retry with the same Idempotency-Key"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, respPayload)
}

func (s *Server) submitOfflineLinks(ctx context.Context, rawText, reqTargetCID string) (map[string]any, error) {
	extracted, parseErrs, err := links.Extract(rawText)
	if err != nil || len(extracted) == 0 {
		return nil, fmt.Errorf("未识别到有效的磁力链、电驴或下载链接")
	}

	s.mu.RLock()
	client := s.client
	defaultCID := strings.TrimSpace(s.p115.OfflineCID)
	if defaultCID == "" {
		defaultCID = s.p115.CloudRootCID
	}
	s.mu.RUnlock()

	targetCID := strings.TrimSpace(reqTargetCID)
	if targetCID == "" {
		targetCID = strings.TrimSpace(defaultCID)
	}
	if targetCID == "" {
		targetCID = "0"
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
		if client == nil {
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
			TargetCID: targetCID,
		})
		if createErr != nil {
			// Concurrent duplicate hit on partial unique index counts as skipped.
			if strings.Contains(strings.ToLower(createErr.Error()), "unique") {
				skipped++
			}
			continue
		}
		created = append(created, t)
		if client != nil {
			toSubmit = append(toSubmit, t)
		}
	}

	// 115 SubmitOffline enforces a strict 10-link batch limit; chunk cleanly.
	submitted := 0
	if client != nil && len(toSubmit) > 0 {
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
					_ = s.store.UpdateTaskStatus(ctx, t.ID, "paused", "offline_submit", "网关冷却中，请稍后点击续跑："+err.Error())
				}
				break
			}
			if err := client.SubmitOffline(ctx, rawLinks, targetCID); err != nil {
				for _, t := range batch {
					_ = s.store.UpdateTaskStatus(ctx, t.ID, "failed", "offline_submit", "115 离线提交失败："+err.Error())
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
				_ = s.store.UpdateTaskStatus(ctx, t.ID, "running", "offline_poll", "已提交至 115 云端离线，等待拉取状态")
			}
		}
	}

	msg := fmt.Sprintf("导入 %d 条链接（提交 115：%d，重复跳过：%d）", len(created), submitted, skipped)
	s.store.AppendLog(ctx, "tasks", "info", msg)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: msg})
	if len(created) > 0 {
		s.notifyEventFields(ctx, "added", notifyMessage{
			Icon:  "📥",
			Title: "已添加离线任务",
			Fields: []notifyField{
				{Label: "新增数量", Value: fmt.Sprintf("%d 条（提交 115：%d，重复跳过：%d）", len(created), submitted, skipped)},
				{Label: "首个任务", Value: created[0].Title, Code: true},
			},
		})
	}

	return map[string]any{
		"ok":           true,
		"created":      len(created),
		"submitted":    submitted,
		"skipped":      skipped,
		"parse_errors": len(parseErrs),
	}, nil
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task id"})
		return
	}
	t, err := s.store.GetTask(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}
	ok, err := s.store.TransitionTaskStatus(r.Context(), id, []string{"queued", "running", "paused", "failed"}, "canceled", "canceled", "用户手动取消")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task id"})
		return
	}
	t, err := s.store.GetTask(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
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
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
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
				writeJSON(w, code, map[string]any{"error": lerr.Error()})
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

	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie 后再续跑"})
		return
	}

	// Atomically claim paused/failed -> queued to prevent duplicate concurrent submissions.
	claimed, err := s.store.TransitionTaskStatus(r.Context(), id, []string{"paused", "failed"}, "queued", "offline_submit", "正在重新提交 115 离线...")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !claimed {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "任务已在执行中或已结束，无需重复续跑"})
		return
	}

	if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
		_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "paused", "offline_submit", "网关冷却中，请稍后重试："+err.Error())
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
		return
	}
	if err := client.SubmitOffline(r.Context(), []string{t.SourceURI}, t.TargetCID); err != nil {
		_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "failed", "offline_submit", "续跑提交失败："+err.Error())
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	_, _ = s.store.TransitionTaskStatus(r.Context(), id, []string{"queued"}, "running", "offline_poll", "已重新提交至 115 云端离线")
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 已续跑提交", id)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "解析种子失败：" + err.Error()})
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
		writeJSON(w, statusCode, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "retried": retried, "failed": failed})
}

func (s *Server) retryFailedTasks(ctx context.Context) (retried int, failed int, statusCode int, err error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil && s.cloudExtractSubmitter == nil {
		return 0, 0, http.StatusPreconditionFailed, fmt.Errorf("请先配置 115 Cookie")
	}
	items, err := s.store.ListRetryableTasks(ctx)
	if err != nil {
		return 0, 0, http.StatusInternalServerError, err
	}
	if len(items) == 0 {
		return 0, 0, http.StatusOK, nil
	}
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
		if client == nil {
			continue
		}
		claimed, cerr := s.store.TransitionTaskStatus(ctx, t.ID, []string{"failed", "paused"}, "queued", "offline_submit", "正在批量重试提交 115 离线...")
		if cerr != nil || !claimed {
			continue
		}
		if gerr := s.gateway.Acquire(ctx, p115.P1ActiveTask); gerr != nil {
			_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "paused", "offline_submit", "网关冷却中："+gerr.Error())
			failed++
			break
		}
		if serr := client.SubmitOffline(ctx, []string{t.SourceURI}, t.TargetCID); serr != nil {
			_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "failed", "offline_submit", "重试提交失败："+serr.Error())
			failed++
			if p115.IsFatalRiskError(serr) {
				break
			}
			continue
		}
		_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"queued"}, "running", "offline_poll", "已重新提交至 115 云端离线")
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
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	msg := fmt.Sprintf("已清理 %d 条任务记录（范围：%s）", deleted, scope)
	s.store.AppendLog(r.Context(), "tasks", "info", msg)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: msg})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}
