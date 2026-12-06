package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

var barkPathLineRe = regexp.MustCompile(`(?im)(?:路径|path)\s*[：:]\s*([^\r\n]+)`)

type BarkTriggerConfig struct {
	Enabled     bool   `json:"enabled"`
	DeviceKey   string `json:"device_key"`
	WindowSec   int    `json:"window_sec"`
	ScanCID     string `json:"scan_cid"`
	ScanName    string `json:"scan_name"`
	AutoExtract bool   `json:"auto_extract"`
	ForwardURL  string `json:"forward_url"`
}

type barkWindowState struct {
	mu           sync.Mutex
	activeWinID  string
	activeCount  int
	activePaths  map[string]bool
	timer        *time.Timer
	lastSignalAt int64
	lastSummary  string
}

func randomBarkKey() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("loom_bark_%d", time.Now().UnixNano())
	}
	return "loom_" + hex.EncodeToString(b)
}

func (s *Server) loadBarkTriggerConfig(ctx context.Context) BarkTriggerConfig {
	cfg := BarkTriggerConfig{
		Enabled:     false,
		WindowSec:   90,
		AutoExtract: true,
	}
	_, _ = s.store.GetJSON(ctx, "bark_trigger_config", &cfg)
	if strings.TrimSpace(cfg.DeviceKey) == "" {
		cfg.DeviceKey = randomBarkKey()
		_ = s.store.SetJSON(ctx, "bark_trigger_config", cfg)
	}
	if cfg.WindowSec < 10 {
		cfg.WindowSec = 90
	}
	if cfg.WindowSec > 600 {
		cfg.WindowSec = 600
	}
	return cfg
}

func (s *Server) handleGetBarkTrigger(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadBarkTriggerConfig(r.Context())
	s.barkWin.mu.Lock()
	activeCount := s.barkWin.activeCount
	lastAt := s.barkWin.lastSignalAt
	lastSummary := s.barkWin.lastSummary
	s.barkWin.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"config":         cfg,
		"active_signals": activeCount,
		"last_signal_at": lastAt,
		"last_summary":   lastSummary,
	})
}

func (s *Server) handlePutBarkTrigger(w http.ResponseWriter, r *http.Request) {
	var req BarkTriggerConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if strings.TrimSpace(req.DeviceKey) == "" {
		req.DeviceKey = randomBarkKey()
	} else {
		req.DeviceKey = strings.TrimSpace(req.DeviceKey)
	}
	if req.WindowSec < 10 {
		req.WindowSec = 10
	}
	if req.WindowSec > 600 {
		req.WindowSec = 600
	}
	fwd, err := validateHTTPURL(req.ForwardURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "透传 Bark 地址无效：" + err.Error()})
		return
	}
	req.ForwardURL = fwd
	req.ScanCID = strings.TrimSpace(req.ScanCID)
	req.ScanName = strings.TrimSpace(req.ScanName)
	if err := s.store.SetJSON(r.Context(), "bark_trigger_config", req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "bark", "info", fmt.Sprintf("已更新 Bark 联动触发配置（窗口 %d 秒，自动解压=%v）", req.WindowSec, req.AutoExtract))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": req})
}

func (s *Server) handleTestBarkTrigger(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadBarkTriggerConfig(r.Context())
	if !cfg.Enabled {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先打开启用开关并点击右上角「保存」"})
		return
	}
	s.ingestBarkSignal(r.Context(), cfg, "Loom 模拟信号", "路径: /离线下载/测试压缩包.zip", "loom-test")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "window_sec": cfg.WindowSec})
}

func (s *Server) handleBarkPush(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceKey string `json:"device_key"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		Group     string `json:"group"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 400, "message": "invalid json"})
		return
	}
	s.processBarkIncoming(w, r, req.DeviceKey, req.Title, req.Body, req.Group)
}

func (s *Server) handleBarkKey(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("device_key")
	title, body, group := extractBarkParams(w, r, "")
	s.processBarkIncoming(w, r, key, title, body, group)
}

func (s *Server) handleBarkWildcard(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("device_key")
	rest := r.PathValue("rest")
	title, body, group := extractBarkParams(w, r, rest)
	s.processBarkIncoming(w, r, key, title, body, group)
}

func extractBarkParams(w http.ResponseWriter, r *http.Request, rest string) (title, body, group string) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var req struct {
			Title string `json:"title"`
			Body  string `json:"body"`
			Group string `json:"group"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req)
		title, body, group = req.Title, req.Body, req.Group
	} else if r.Method == http.MethodPost && strings.Contains(ct, "application/x-www-form-urlencoded") {
		_ = r.ParseForm()
		title = r.FormValue("title")
		body = r.FormValue("body")
		group = r.FormValue("group")
	}
	q := r.URL.Query()
	if title == "" {
		title = q.Get("title")
	}
	if body == "" {
		body = q.Get("body")
	}
	if group == "" {
		group = q.Get("group")
	}
	rest = strings.Trim(rest, "/")
	if rest != "" {
		if idx := strings.Index(rest, "/"); idx >= 0 {
			pTitle, _ := url.PathUnescape(rest[:idx])
			pBody, _ := url.PathUnescape(rest[idx+1:])
			if title == "" {
				title = pTitle
			}
			if body == "" {
				body = pBody
			}
		} else {
			pBody, _ := url.PathUnescape(rest)
			if body == "" {
				body = pBody
			}
		}
	}
	return strings.TrimSpace(title), strings.TrimSpace(body), strings.TrimSpace(group)
}

func (s *Server) processBarkIncoming(w http.ResponseWriter, r *http.Request, key, title, body, group string) {
	cfg := s.loadBarkTriggerConfig(r.Context())
	if !cfg.Enabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"code": 403, "message": "bark trigger disabled"})
		return
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(key) != cfg.DeviceKey {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 401, "message": "invalid device_key"})
		return
	}
	s.ingestBarkSignal(r.Context(), cfg, title, body, group)
	writeJSON(w, http.StatusOK, map[string]any{"code": 200, "message": "success", "timestamp": time.Now().Unix()})
}

func normalizeBarkPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if unesc, err := url.PathUnescape(s); err == nil {
		s = unesc
	}
	s = strings.ReplaceAll(s, "\\", "/")
	parts := make([]string, 0, 8)
	for _, seg := range strings.Split(s, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return ""
		}
		parts = append(parts, seg)
	}
	if len(parts) == 0 {
		return ""
	}
	return "/" + strings.Join(parts, "/")
}

func (s *Server) ingestBarkSignal(ctx context.Context, cfg BarkTriggerConfig, title, body, group string) {
	reported := ""
	if m := barkPathLineRe.FindStringSubmatch(body); len(m) >= 2 {
		reported = normalizeBarkPath(m[1])
	} else if m := barkPathLineRe.FindStringSubmatch(title); len(m) >= 2 {
		reported = normalizeBarkPath(m[1])
	}

	// Passthrough forward to real Bark server if configured.
	if cfg.ForwardURL != "" {
		go func(fwdURL, t, b, g string) {
			defer func() { _ = recover() }()
			payload, _ := json.Marshal(map[string]any{"title": t, "body": b, "group": g})
			hc := &http.Client{Timeout: 10 * time.Second}
			if resp, err := hc.Post(fwdURL, "application/json", bytes.NewReader(payload)); err == nil {
				resp.Body.Close()
			}
		}(cfg.ForwardURL, title, body, group)
	}

	winDur := time.Duration(cfg.WindowSec) * time.Second
	if winDur <= 0 {
		winDur = 90 * time.Second
	}

	s.barkWin.mu.Lock()
	if s.barkWin.activeWinID == "" {
		winID := fmt.Sprintf("bwin_%d", time.Now().UnixNano())
		s.barkWin.activeWinID = winID
		s.barkWin.activeCount = 1
		s.barkWin.activePaths = map[string]bool{}
		s.barkWin.timer = time.AfterFunc(winDur, func() {
			s.fireBarkWindow(winID)
		})
	} else {
		s.barkWin.activeCount++
	}
	if reported != "" {
		s.barkWin.activePaths[reported] = true
	}
	cnt := s.barkWin.activeCount
	s.barkWin.lastSignalAt = time.Now().Unix()
	s.barkWin.mu.Unlock()

	msg := fmt.Sprintf("收到 Bark 信号（当前窗口累计 %d 条，%d 秒后触发）", cnt, cfg.WindowSec)
	if reported != "" {
		msg += "：" + reported
	}
	s.store.AppendLog(ctx, "bark", "info", msg)
	s.bus.Publish(events.Event{Type: "bark_signal", Topic: "bark", Message: msg})
}

func (s *Server) fireBarkWindow(winID string) {
	s.barkWin.mu.Lock()
	if s.barkWin.activeWinID != winID {
		s.barkWin.mu.Unlock()
		return
	}
	count := s.barkWin.activeCount
	paths := make([]string, 0, len(s.barkWin.activePaths))
	for p := range s.barkWin.activePaths {
		paths = append(paths, p)
	}
	pathCount := len(paths)
	s.barkWin.activeWinID = ""
	s.barkWin.activeCount = 0
	s.barkWin.activePaths = nil
	s.barkWin.timer = nil
	s.barkWin.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cfg := s.loadBarkTriggerConfig(ctx)
	scanCID := strings.TrimSpace(cfg.ScanCID)
	if scanCID == "" {
		s.mu.RLock()
		scanCID = strings.TrimSpace(s.p115.OfflineCID)
		if scanCID == "" {
			scanCID = strings.TrimSpace(s.p115.CloudRootCID)
		}
		s.mu.RUnlock()
	}
	if scanCID == "" {
		scanCID = "0"
	}

	// Directional sub-path scan: resolve reported Bark paths to specific subdir CIDs to minimize API calls.
	targetCIDs := make([]string, 0, len(paths)+1)
	seenCID := map[string]bool{}
	for _, rp := range paths {
		if resolved := s.resolveSubdirByPath(ctx, scanCID, rp); resolved != "" && !seenCID[resolved] {
			seenCID[resolved] = true
			targetCIDs = append(targetCIDs, resolved)
		}
	}
	if len(targetCIDs) == 0 {
		targetCIDs = append(targetCIDs, scanCID)
	}

	var items []WorkbenchPlanItem
	var lastErr error
	for _, tcid := range targetCIDs {
		part, err := s.scanWorkbenchItems(ctx, tcid)
		if err != nil {
			lastErr = err
			continue
		}
		items = append(items, part...)
	}
	if len(items) == 0 && lastErr != nil {
		summary := fmt.Sprintf("Bark 窗口触发扫描失败（合并 %d 条）：%v", count, lastErr)
		s.barkWin.mu.Lock()
		s.barkWin.lastSummary = summary
		s.barkWin.mu.Unlock()
		s.store.AppendLog(ctx, "bark", "warn", summary)
		return
	}

	submitted := 0
	if cfg.AutoExtract {
		for _, it := range items {
			if it.BundleKind == archive.BundleArchive && it.ExtractRoute == extract.RouteCloud115 && it.Pickcode != "" {
				if err := s.submitCloudExtractAuto(ctx, it); err == nil {
					submitted++
				}
			}
		}
	}

	summary := fmt.Sprintf("Bark 窗口到期（合并 %d 条信号 / %d 个路径）：扫描 %d 项，自动提交云解压 %d 个压缩包", count, pathCount, len(items), submitted)
	s.barkWin.mu.Lock()
	s.barkWin.lastSummary = summary
	s.barkWin.mu.Unlock()
	s.store.AppendLog(ctx, "bark", "info", summary)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "bark", Message: summary})
}

func (s *Server) submitCloudExtractAuto(ctx context.Context, it WorkbenchPlanItem) error {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return fmt.Errorf("未连接 115")
	}
	if !s.cloudExtractMu.TryLock() {
		return fmt.Errorf("云端解压忙碌")
	}
	defer s.cloudExtractMu.Unlock()

	unpackCfg := s.loadUnpackConfig(ctx)
	attempts := []string{""}
	for i, p := range unpackCfg.Passwords {
		if i >= extract.Cloud115MaxPasswordTries {
			break
		}
		attempts = append(attempts, p)
	}
	var st string
	var err error
	for _, pwd := range attempts {
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return err
		}
		st, err = client.PrepareExtract(ctx, it.Pickcode, pwd)
		if err != nil {
			return err
		}
		if st == "password" {
			continue
		}
		for _, wait := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
			if st == "success" || st == "password" || st == "failed" {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				return err
			}
			st, err = client.InspectExtract(ctx, it.Pickcode)
			if err != nil {
				return err
			}
		}
		if st == "success" || st == "failed" {
			break
		}
	}
	if st != "success" {
		return fmt.Errorf("预处理未就绪：%s", st)
	}

	targetCID := strings.TrimSpace(unpackCfg.ExtractOutputCID)
	if targetCID == "" {
		targetCID = it.SourceCID
	}
	if targetCID == "" {
		targetCID = "0"
	}
	dateLabel := ""
	if unpackCfg.OutputDateDir == nil || *unpackCfg.OutputDateDir {
		today := time.Now().Format("2006-01-02")
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return err
		}
		if dateCID, derr := client.EnsureFolder(ctx, targetCID, today); derr == nil && dateCID != "" {
			targetCID = dateCID
			dateLabel = today
		}
	}
	if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
		return err
	}
	extractID, err := client.StartExtract(ctx, it.Pickcode, targetCID)
	if err != nil {
		return err
	}
	detail := "Bark 联动触发 115 云端解压，后台自动追踪进度"
	if dateLabel != "" {
		detail = fmt.Sprintf("Bark 联动解压至 %s 日期目录，后台自动追踪进度", dateLabel)
	}
	sourceMeta := fmt.Sprintf("%s|%s|%s", it.Pickcode, it.FID, it.SourceCID)
	_, _ = s.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: sourceMeta,
		Identity:  extractID,
		Title:     fmt.Sprintf("云端解压：%s", it.OriginalName),
		Status:    "running",
		Stage:     "extract_poll",
		Detail:    detail,
		TargetCID: targetCID,
	})
	return nil
}

func (s *Server) resolveSubdirByPath(ctx context.Context, rootCID, rawPath string) string {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return ""
	}
	segs := strings.Split(strings.Trim(rawPath, "/"), "/")
	if len(segs) == 0 {
		return ""
	}
	if len(segs) > 6 {
		segs = segs[:6]
	}
	cur := rootCID
	matchedAny := false
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			break
		}
		page, err := client.Files(ctx, cur, 0)
		if err != nil {
			break
		}
		found := ""
		for _, f := range page.Files {
			if f.IsDir && strings.EqualFold(f.Name, seg) {
				found = f.FID
				break
			}
		}
		if found == "" {
			break
		}
		cur = found
		matchedAny = true
	}
	if !matchedAny {
		return ""
	}
	return cur
}
