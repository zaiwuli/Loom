package api

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/worker"
)

// SorterLinkConfig persists the direct HTTP bidirectional link between Loom and Loom Sorter.
type SorterLinkConfig struct {
	Enabled             bool   `json:"enabled"`
	SorterURL           string `json:"sorter_url"`
	SelfURL             string `json:"self_url,omitempty"`
	SecretSealed        string `json:"secret_sealed,omitempty"`
	NotifyOnExtractDone *bool  `json:"notify_on_extract_done"`
	NotifyOnOfflineDone *bool  `json:"notify_on_offline_done"`
	LastPairedAt        string `json:"last_paired_at,omitempty"`
	LastNotifyAt        string `json:"last_notify_at,omitempty"`
}

type sorterSortedMeta struct {
	PlanID   string `json:"plan_id,omitempty"`
	SortedAt string `json:"sorted_at,omitempty"`
}

func normalizeLinkHTTPURL(raw string) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return "", nil
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("无效的服务地址，请输入例如 http://192.168.1.10:5657")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func inferLoomOrigin(r *http.Request) string {
	if orig := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/"); orig != "" {
		return orig
	}
	if host := strings.TrimSpace(r.Host); host != "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		return scheme + "://" + host
	}
	return ""
}

func (s *Server) loadSorterLinkConfig(ctx context.Context) (SorterLinkConfig, string) {
	cfg := SorterLinkConfig{
		NotifyOnExtractDone: boolPtr(true),
		NotifyOnOfflineDone: boolPtr(false),
	}
	_, _ = s.store.GetJSON(ctx, "sorter_link_config", &cfg)
	if cfg.NotifyOnExtractDone == nil {
		cfg.NotifyOnExtractDone = boolPtr(true)
	}
	if cfg.NotifyOnOfflineDone == nil {
		cfg.NotifyOnOfflineDone = boolPtr(false)
	}
	plainSecret := ""
	if cfg.SecretSealed != "" {
		if dec, err := s.store.OpenString(cfg.SecretSealed); err == nil {
			plainSecret = strings.TrimSpace(dec)
		}
	}
	return cfg, plainSecret
}

func (s *Server) saveSorterLinkConfig(ctx context.Context, cfg SorterLinkConfig) error {
	s.sorterLinkMu.Lock()
	defer s.sorterLinkMu.Unlock()
	if cfg.NotifyOnExtractDone == nil {
		cfg.NotifyOnExtractDone = boolPtr(true)
	}
	if cfg.NotifyOnOfflineDone == nil {
		cfg.NotifyOnOfflineDone = boolPtr(false)
	}
	return s.store.SetJSON(ctx, "sorter_link_config", cfg)
}

func (s *Server) verifyIncomingSorterSecret(r *http.Request) bool {
	_, expected := s.loadSorterLinkConfig(r.Context())
	if expected == "" {
		// Fail-closed: require a configured pairing secret before accepting /api/v1/link/* requests.
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-Link-Secret"))
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

// verifyHandshakeSecret gates only the pairing handshake: with no secret
// configured yet, the first handshake is accepted and its secret adopted by
// the handler, making one-click pairing work from either direction. Once a
// secret exists it must match. All other link endpoints stay fail-closed.
func (s *Server) verifyHandshakeSecret(r *http.Request) bool {
	_, expected := s.loadSorterLinkConfig(r.Context())
	got := strings.TrimSpace(r.Header.Get("X-Link-Secret"))
	if expected == "" {
		// Adopt-on-first-pair requires a presented secret to adopt; a bare
		// handshake with no secret anywhere stays rejected.
		return got != ""
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

func (s *Server) loadSorterSortedMap(ctx context.Context) map[string]sorterSortedMeta {
	out := map[string]sorterSortedMeta{}
	_, _ = s.store.GetJSON(ctx, "sorter_sorted_tasks", &out)
	if out == nil {
		out = map[string]sorterSortedMeta{}
	}
	return out
}

func (s *Server) currentLoomDirMeta(ctx context.Context) (cloudRootCID, cloudRootName, extractOutCID, extractOutName, offlineCID, offlineName string) {
	s.mu.RLock()
	cloudRootCID = strings.TrimSpace(s.p115.CloudRootCID)
	cloudRootName = strings.TrimSpace(s.p115.CloudRootName)
	offlineCID = strings.TrimSpace(s.p115.OfflineCID)
	offlineName = strings.TrimSpace(s.p115.OfflineName)
	s.mu.RUnlock()
	unpack := s.loadUnpackConfig(ctx)
	extractOutCID = strings.TrimSpace(unpack.ExtractOutputCID)
	extractOutName = strings.TrimSpace(unpack.ExtractOutputName)
	return
}

func (s *Server) handleGetSorterLink(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.loadSorterLinkConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":                cfg.Enabled,
		"sorter_url":             cfg.SorterURL,
		"self_url":               cfg.SelfURL,
		"has_secret":             cfg.SecretSealed != "",
		"notify_on_extract_done": cfg.NotifyOnExtractDone == nil || *cfg.NotifyOnExtractDone,
		"notify_on_offline_done": cfg.NotifyOnOfflineDone != nil && *cfg.NotifyOnOfflineDone,
		"last_paired_at":         cfg.LastPairedAt,
		"last_notify_at":         cfg.LastNotifyAt,
	})
}

func (s *Server) handlePutSorterLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled             *bool   `json:"enabled"`
		SorterURL           *string `json:"sorter_url"`
		ClearSorterURL      bool    `json:"clear_sorter_url"`
		SelfURL             *string `json:"self_url"`
		Secret              string  `json:"secret"`
		ClearSecret         bool    `json:"clear_secret"`
		NotifyOnExtractDone *bool   `json:"notify_on_extract_done"`
		NotifyOnOfflineDone *bool   `json:"notify_on_offline_done"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的请求格式"})
		return
	}
	cur, _ := s.loadSorterLinkConfig(r.Context())
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.ClearSorterURL {
		cur.SorterURL = ""
	} else if req.SorterURL != nil {
		u, err := normalizeLinkHTTPURL(*req.SorterURL)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		cur.SorterURL = u
	}
	if req.SelfURL != nil && strings.TrimSpace(*req.SelfURL) != "" {
		u, err := normalizeLinkHTTPURL(*req.SelfURL)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		cur.SelfURL = u
	}
	if req.NotifyOnExtractDone != nil {
		cur.NotifyOnExtractDone = boolPtr(*req.NotifyOnExtractDone)
	}
	if req.NotifyOnOfflineDone != nil {
		cur.NotifyOnOfflineDone = boolPtr(*req.NotifyOnOfflineDone)
	}
	if req.ClearSecret {
		cur.SecretSealed = ""
	} else if strings.TrimSpace(req.Secret) != "" {
		if sealed, err := s.store.SealString(strings.TrimSpace(req.Secret)); err == nil {
			cur.SecretSealed = sealed
		}
	}
	if err := s.saveSorterLinkConfig(r.Context(), cur); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.bus.Publish(events.Event{Type: "config_updated", Topic: "sorter_link", Message: "已更新整理工具联动设置"})
	s.handleGetSorterLink(w, r)
}

// handlePairWithSorter initiates 1-click bidirectional pairing from Loom -> Loom Sorter.
func (s *Server) handlePairWithSorter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SorterURL           string `json:"sorter_url"`
		SelfURL             string `json:"self_url"`
		Secret              string `json:"secret"`
		NotifyOnExtractDone *bool  `json:"notify_on_extract_done"`
		NotifyOnOfflineDone *bool  `json:"notify_on_offline_done"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req)

	cur, existingSecret := s.loadSorterLinkConfig(r.Context())
	sorterURL := strings.TrimSpace(req.SorterURL)
	if sorterURL == "" {
		sorterURL = cur.SorterURL
	}
	sorterURL, err := normalizeLinkHTTPURL(sorterURL)
	if err != nil || sorterURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "请先填写整理工具 (Loom Sorter) 的访问地址，例如 http://192.168.1.10:5657"})
		return
	}

	selfURL := strings.TrimSpace(req.SelfURL)
	if selfURL == "" {
		selfURL = cur.SelfURL
	}
	if selfURL == "" {
		selfURL = inferLoomOrigin(r)
	}
	selfURL, _ = normalizeLinkHTTPURL(selfURL)

	secret := strings.TrimSpace(req.Secret)
	if secret == "" {
		secret = existingSecret
	}

	cloudCID, cloudName, extCID, extName, offCID, offName := s.currentLoomDirMeta(r.Context())
	payload, _ := json.Marshal(map[string]any{
		"loom_url":            selfURL,
		"secret":              secret,
		"cloud_root_cid":      cloudCID,
		"cloud_root_name":     cloudName,
		"extract_output_cid":  extCID,
		"extract_output_name": extName,
		"offline_cid":         offCID,
		"offline_name":        offName,
	})

	if _, err := validateHTTPURLWithOptions(sorterURL, s.allowLoopbackLinks); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, sorterURL+"/api/v1/link/handshake", bytes.NewReader(payload))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if secret != "" {
		httpReq.Header.Set("X-Link-Secret", secret)
	}
	cli := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := cli.Do(httpReq)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "无法连接到整理工具：" + err.Error()})
		return
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode >= 400 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": fmt.Sprintf("整理工具拒绝配对 (HTTP %d)", resp.StatusCode)})
		return
	}

	var hs struct {
		OK           bool   `json:"ok"`
		Service      string `json:"service"`
		Version      string `json:"version"`
		CD2Connected bool   `json:"cd2_connected"`
		OnNotifyMode string `json:"on_notify_mode"`
		Error        string `json:"error"`
	}
	if err := json.Unmarshal(rawResp, &hs); err != nil || !hs.OK {
		msg := hs.Error
		if msg == "" {
			msg = "目标地址不是有效的 Loom Sorter 服务"
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": msg})
		return
	}

	cur.Enabled = true
	cur.SorterURL = sorterURL
	cur.SelfURL = selfURL
	if req.NotifyOnExtractDone != nil {
		cur.NotifyOnExtractDone = boolPtr(*req.NotifyOnExtractDone)
	}
	if req.NotifyOnOfflineDone != nil {
		cur.NotifyOnOfflineDone = boolPtr(*req.NotifyOnOfflineDone)
	}
	if secret != "" {
		if sealed, err := s.store.SealString(secret); err == nil {
			cur.SecretSealed = sealed
		}
	}
	cur.LastPairedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveSorterLinkConfig(r.Context(), cur)

	s.store.AppendLog(r.Context(), "system", "info", fmt.Sprintf("已与整理工具 (%s) 完成双向配对", sorterURL))
	s.bus.Publish(events.Event{Type: "config_updated", Topic: "sorter_link", Message: "整理工具双向配对成功"})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"sorter_url":     sorterURL,
		"sorter_version": hs.Version,
		"cd2_connected":  hs.CD2Connected,
		"on_notify_mode": hs.OnNotifyMode,
	})
}

// handleLinkHandshake accepts pairing initiated by Loom Sorter -> Loom.
func (s *Server) handleLinkHandshake(w http.ResponseWriter, r *http.Request) {
	if !s.verifyHandshakeSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "配对码不匹配"})
		return
	}
	var req struct {
		SorterURL string `json:"sorter_url"`
		Secret    string `json:"secret"`
		Version   string `json:"version"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req)
	adoptSecret := strings.TrimSpace(req.Secret)
	if adoptSecret == "" {
		adoptSecret = strings.TrimSpace(r.Header.Get("X-Link-Secret"))
	}

	cur, _ := s.loadSorterLinkConfig(r.Context())
	if u, err := normalizeLinkHTTPURL(req.SorterURL); err == nil && u != "" {
		cur.Enabled = true
		cur.SorterURL = u
		if cur.SelfURL == "" {
			cur.SelfURL = inferLoomOrigin(r)
		}
		if adoptSecret != "" && cur.SecretSealed == "" {
			if sealed, err := s.store.SealString(adoptSecret); err == nil {
				cur.SecretSealed = sealed
			}
		}
		cur.LastPairedAt = time.Now().UTC().Format(time.RFC3339)
		_ = s.saveSorterLinkConfig(r.Context(), cur)
		s.store.AppendLog(r.Context(), "system", "info", fmt.Sprintf("已接受整理工具 (%s) 的双向配对请求", u))
		s.bus.Publish(events.Event{Type: "config_updated", Topic: "sorter_link", Message: "整理工具已完成双向配对"})
	}

	cloudCID, cloudName, extCID, extName, offCID, offName := s.currentLoomDirMeta(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"service":             "loom",
		"version":             s.cfg.Version,
		"cloud_root_cid":      cloudCID,
		"cloud_root_name":     cloudName,
		"extract_output_cid":  extCID,
		"extract_output_name": extName,
		"offline_cid":         offCID,
		"offline_name":        offName,
	})
}

// handleLinkTasks exposes Loom's recent tasks and active directory locks to Loom Sorter over HTTP.
func (s *Server) handleLinkTasks(w http.ResponseWriter, r *http.Request) {
	if !s.verifyIncomingSorterSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "配对码校验失败"})
		return
	}
	ctx := r.Context()
	tasks, err := s.store.ListTasks(ctx, 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	cloudCID, cloudName, extCID, extName, offCID, offName := s.currentLoomDirMeta(ctx)

	type linkTaskItem struct {
		ID              int64  `json:"id"`
		Kind            string `json:"kind"`
		Title           string `json:"title"`
		Status          string `json:"status"`
		Stage           string `json:"stage"`
		Detail          string `json:"detail"`
		TargetCID       string `json:"target_cid"`
		CreatedAt       int64  `json:"created_at"`
		UpdatedAt       int64  `json:"updated_at"`
		ResolvedBackend string `json:"resolved_backend"`
		ResolvedRef     string `json:"resolved_ref"`
		ResolvedLabel   string `json:"resolved_label"`
	}

	items := make([]linkTaskItem, 0, len(tasks))
	lockSet := map[string]bool{}
	lockedCIDs := make([]string, 0)

	for _, t := range tasks {
		cid := strings.TrimSpace(t.TargetCID)
		// Skip local-only extract tasks since Sorter operates on 115 cloud tasks.
		if t.Stage == "local_extract" && (cid == "" || cid == "0") {
			continue
		}
		// Lock CIDs for queued, running, or paused tasks (aligned with loom-sorter bridge).
		if (t.Status == "queued" || t.Status == "running" || t.Status == "paused") && cid != "" && cid != "0" && !lockSet[cid] {
			lockSet[cid] = true
			lockedCIDs = append(lockedCIDs, cid)
		}
		resolvedBackend := ""
		resolvedRef := ""
		resolvedLabel := ""
		if cid != "" && cid != "0" {
			resolvedBackend = "p115"
			resolvedRef = cid
			switch {
			case cid == extCID && extName != "":
				resolvedLabel = extName
			case cid == offCID && offName != "":
				resolvedLabel = offName
			case cid == cloudCID && cloudName != "":
				resolvedLabel = cloudName
			default:
				resolvedLabel = "115 云端目录"
			}
		}
		items = append(items, linkTaskItem{
			ID:              t.ID,
			Kind:            t.Kind,
			Title:           t.Title,
			Status:          t.Status,
			Stage:           t.Stage,
			Detail:          t.Detail,
			TargetCID:       cid,
			CreatedAt:       t.CreatedAt,
			UpdatedAt:       t.UpdatedAt,
			ResolvedBackend: resolvedBackend,
			ResolvedRef:     resolvedRef,
			ResolvedLabel:   resolvedLabel,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"cloud_root_cid":      cloudCID,
		"cloud_root_name":     cloudName,
		"extract_output_cid":  extCID,
		"extract_output_name": extName,
		"offline_cid":         offCID,
		"offline_name":        offName,
		"active_locked_cids":  lockedCIDs,
		"items":               items,
	})
}

// handleLinkTaskSorted receives completion feedback from Loom Sorter and marks the Loom task as sorted.
func (s *Server) handleLinkTaskSorted(w http.ResponseWriter, r *http.Request) {
	if !s.verifyIncomingSorterSecret(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "配对码校验失败"})
		return
	}
	var req struct {
		TaskID   int64  `json:"task_id"`
		PlanID   string `json:"plan_id"`
		SortedAt string `json:"sorted_at"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil || req.TaskID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "无效的 task_id"})
		return
	}
	sortedAt := strings.TrimSpace(req.SortedAt)
	if sortedAt == "" {
		sortedAt = time.Now().UTC().Format(time.RFC3339)
	}
	ctx := r.Context()
	s.sorterLinkMu.Lock()
	m := s.loadSorterSortedMap(ctx)
	m[strconv.FormatInt(req.TaskID, 10)] = sorterSortedMeta{
		PlanID:   strings.TrimSpace(req.PlanID),
		SortedAt: sortedAt,
	}
	const maxSortedEntries = 500
	for len(m) > maxSortedEntries {
		oldestKey := ""
		oldestAt := ""
		for k, v := range m {
			if oldestKey == "" || v.SortedAt < oldestAt {
				oldestKey = k
				oldestAt = v.SortedAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(m, oldestKey)
	}
	saveErr := s.store.SetJSON(ctx, "sorter_sorted_tasks", m)
	s.sorterLinkMu.Unlock()
	if saveErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": saveErr.Error()})
		return
	}
	s.store.AppendLog(ctx, "system", "info", fmt.Sprintf("整理工具已回传完成状态：任务 #%d 已整理", req.TaskID))
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "sorter_link", Message: fmt.Sprintf("任务 #%d 已在整理工具中完成整理", req.TaskID)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": req.TaskID})
}

// postSorterLinkNotify asynchronously POSTs a link payload to Sorter.
func (s *Server) postSorterLinkNotify(payload []byte, secret, sorterURL, title string) {
	s.safeGo("notify_sorter_task_done", func() {
		reqCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, sorterURL+"/api/v1/link/notify", bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if secret != "" {
			req.Header.Set("X-Link-Secret", secret)
		}
		cli := &http.Client{Timeout: 6 * time.Second}
		resp, err := cli.Do(req)
		if err != nil {
			s.store.AppendLog(reqCtx, "system", "warn", fmt.Sprintf("通知整理工具失败（%s）：%v", title, err))
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 400 {
			s.store.AppendLog(reqCtx, "system", "warn", fmt.Sprintf("整理工具返回异常 HTTP %d（%s）", resp.StatusCode, title))
			return
		}
		cur, _ := s.loadSorterLinkConfig(reqCtx)
		cur.LastNotifyAt = time.Now().UTC().Format(time.RFC3339)
		_ = s.saveSorterLinkConfig(reqCtx, cur)
		s.store.AppendLog(reqCtx, "system", "info", fmt.Sprintf("已实时通知整理工具：%s", title))
	})
}

// notifySorterTaskDone pushes a real-time completion event to Loom Sorter when a cloud task finishes.
func (s *Server) notifySorterTaskDone(ctx context.Context, t worker.TaskItem, detail, manifestID string) {
	cfg, secret := s.loadSorterLinkConfig(ctx)
	if !cfg.Enabled || strings.TrimSpace(cfg.SorterURL) == "" {
		return
	}
	cid := strings.TrimSpace(t.TargetCID)
	if cid == "" || cid == "0" {
		return
	}
	if t.Kind == "extract" {
		if cfg.NotifyOnExtractDone != nil && !*cfg.NotifyOnExtractDone {
			return
		}
	} else {
		if cfg.NotifyOnOfflineDone == nil || !*cfg.NotifyOnOfflineDone {
			return
		}
	}

	_, cloudName, _, extName, _, offName := s.currentLoomDirMeta(ctx)
	outName := extName
	if t.Kind != "extract" && offName != "" {
		outName = offName
	}
	if outName == "" {
		outName = cloudName
	}

	nowUnix := time.Now().Unix()
	createdAt := nowUnix
	updatedAt := nowUnix
	if fullTask, err := s.store.GetTask(ctx, t.ID); err == nil && fullTask != nil {
		if fullTask.CreatedAt > 0 {
			createdAt = fullTask.CreatedAt
		}
		if fullTask.UpdatedAt > 0 {
			updatedAt = fullTask.UpdatedAt
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"event":               "task_done",
		"link_protocol":       1,
		"task_id":             t.ID,
		"kind":                t.Kind,
		"title":               t.Title,
		"status":              "done",
		"stage":               "done",
		"detail":              detail,
		"target_cid":          cid,
		"manifest_id":         manifestID,
		"output_name":         outName,
		"cloud_root_name":     cloudName,
		"extract_output_name": extName,
		"offline_name":        offName,
		"created_at":          createdAt,
		"updated_at":          updatedAt,
	})
	s.postSorterLinkNotify(payload, secret, cfg.SorterURL, t.Title)
}

// notifySorterLocalDone pushes a local 7zz extract completion to Sorter so it
// can trigger its unified handoff reconcile immediately instead of waiting for
// the next poll. aliasRef is the root-aliased output ref (media:/..., work:/...).
func (s *Server) notifySorterLocalDone(ctx context.Context, taskID int64, title, manifestID, aliasRef string) {
	cfg, secret := s.loadSorterLinkConfig(ctx)
	if !cfg.Enabled || strings.TrimSpace(cfg.SorterURL) == "" {
		return
	}
	if cfg.NotifyOnExtractDone != nil && !*cfg.NotifyOnExtractDone {
		return
	}
	outName := aliasRef
	if idx := strings.LastIndex(aliasRef, "/"); idx >= 0 && idx+1 < len(aliasRef) {
		outName = aliasRef[idx+1:]
	}
	payload, _ := json.Marshal(map[string]any{
		"event":         "task_done",
		"link_protocol": 1,
		"task_id":       taskID,
		"kind":          "extract",
		"title":         title,
		"status":        "done",
		"stage":         "done",
		"detail":        "本地解压完成",
		"backend":       "local",
		"output_ref":    aliasRef,
		"manifest_id":   manifestID,
		"output_name":   outName,
	})
	s.postSorterLinkNotify(payload, secret, cfg.SorterURL, title)
}
