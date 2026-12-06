package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/ocr"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/plugins"
	"github.com/zaiwuli/Loom/internal/storage"
	"github.com/zaiwuli/Loom/internal/worker"
)

type P115Config struct {
	Cookie       string `json:"cookie,omitempty"`
	CookieSealed string `json:"cookie_sealed,omitempty"`
	HasCookie    bool   `json:"has_cookie"`
	CloudRootCID string `json:"cloud_root_cid"`
	ScanDepth    int    `json:"scan_depth"`
}

type OCRConfig struct {
	Endpoint string `json:"endpoint"`
	Enabled  bool   `json:"enabled"`
}

type folderItem struct {
	CID  string `json:"cid"`
	Name string `json:"name"`
}

type Server struct {
	cfg       config.Config
	store     *storage.Store
	bus       *events.Bus
	gateway   *p115.Gateway
	gov       *p115.Governor
	distFS    fs.FS
	startedAt time.Time
	bgCtx     context.Context

	mu               sync.RWMutex
	client           *p115.Client
	p115             P115Config
	cookieDecryptErr bool
	ocrCfg           OCRConfig
	ocrClient        *ocr.Client
	cloudExtractMu   sync.Mutex
	workbenchExecMu  sync.Mutex
	mux              *http.ServeMux
}

func NewServer(cfg config.Config, st *storage.Store, bus *events.Bus, distFS fs.FS) *Server {
	s := &Server{
		cfg:       cfg,
		store:     st,
		bus:       bus,
		gateway:   p115.NewGateway(350 * time.Millisecond),
		gov:       p115.NewGovernor(0),
		bgCtx:     context.Background(),
		distFS:    distFS,
		startedAt: time.Now(),
		mux:       http.NewServeMux(),
	}
	s.reloadP115(context.Background())
	s.reloadOCR(context.Background())
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.mux }

// StartBackground launches Loom's background 115 offline poller until ctx is canceled.
type pollerStoreAdapter struct{ store *storage.Store }

func (a pollerStoreAdapter) ListActiveOfflineTasks(ctx context.Context) ([]worker.TaskItem, error) {
	rows, err := a.store.ListActiveOfflineTasks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]worker.TaskItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, worker.TaskItem{ID: r.ID, Title: r.Title, Status: r.Status, Stage: r.Stage, Identity: r.Identity})
	}
	return out, nil
}
func (a pollerStoreAdapter) TransitionTaskStatus(ctx context.Context, id int64, allowedFrom []string, status, stage, detail string) (bool, error) {
	return a.store.TransitionTaskStatus(ctx, id, allowedFrom, status, stage, detail)
}
func (a pollerStoreAdapter) AppendLog(ctx context.Context, topic, level, msg string) {
	a.store.AppendLog(ctx, topic, level, msg)
}

func (s *Server) StartBackground(ctx context.Context) {
	s.bgCtx = ctx
	poller := worker.NewPoller(pollerStoreAdapter{store: s.store}, s.bus, s.gateway, func() worker.OfflineClient {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.client == nil {
			return nil
		}
		return s.client
	}, 20*time.Second)
	poller.Start(ctx)
}

func (s *Server) reloadP115(ctx context.Context) {
	var pc P115Config
	if ok, err := s.store.GetJSON(ctx, "p115_config", &pc); err == nil && ok {
		plainCookie := ""
		decryptFailed := false
		if pc.CookieSealed != "" {
			if dec, err := s.store.OpenString(pc.CookieSealed); err == nil {
				plainCookie = strings.TrimSpace(dec)
			} else {
				decryptFailed = true
				s.store.AppendLog(ctx, "system", "error", "115 Cookie 解密失败（请检查 secret.key 或重新保存 Cookie）")
			}
		} else if strings.TrimSpace(pc.Cookie) != "" {
			plainCookie = strings.TrimSpace(pc.Cookie)
		}
		pc.Cookie = ""
		pc.HasCookie = plainCookie != ""

		s.mu.Lock()
		s.p115 = pc
		s.cookieDecryptErr = decryptFailed
		if plainCookie != "" {
			if c, err := p115.NewClient(plainCookie, s.gov); err == nil {
				c.SetOnCooldown(s.gateway.TriggerCooldown)
				s.client = c
			} else {
				s.client = nil
			}
		} else {
			s.client = nil
		}
		s.mu.Unlock()
	}
}

func (s *Server) reloadOCR(ctx context.Context) {
	oc := OCRConfig{Endpoint: s.cfg.OCRURL, Enabled: s.cfg.OCRURL != ""}
	if ok, err := s.store.GetJSON(ctx, "ocr_config", &oc); err == nil && ok {
		oc.Endpoint = strings.TrimRight(strings.TrimSpace(oc.Endpoint), "/")
	}
	s.mu.Lock()
	s.ocrCfg = oc
	if oc.Enabled && oc.Endpoint != "" {
		s.ocrClient = ocr.NewClient(oc.Endpoint, nil)
	} else {
		s.ocrClient = nil
	}
	s.mu.Unlock()
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/plugins", s.handlePlugins)
	s.mux.HandleFunc("GET /api/v1/events", s.handleSSE)
	s.mux.HandleFunc("GET /api/v1/logs", s.handleLogs)
	s.mux.HandleFunc("GET /api/v1/settings/p115", s.handleGetP115)
	s.mux.HandleFunc("PUT /api/v1/settings/p115", s.handlePutP115)
	s.mux.HandleFunc("GET /api/v1/settings/ocr", s.handleGetOCR)
	s.mux.HandleFunc("PUT /api/v1/settings/ocr", s.handlePutOCR)
	s.mux.HandleFunc("POST /api/v1/ocr/ping", s.handlePingOCR)
	s.mux.HandleFunc("GET /api/v1/p115/folders", s.handleListFolders)
	s.mux.HandleFunc("POST /api/v1/p115/init-dirs", s.handleInitCloudDirs)
	s.mux.HandleFunc("GET /api/v1/rules", s.handleGetRules)
	s.mux.HandleFunc("PUT /api/v1/rules", s.handlePutRules)
	s.mux.HandleFunc("POST /api/v1/rules/preview", s.handlePreviewRule)
	s.mux.HandleFunc("GET /api/v1/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/v1/tasks/magnet", s.handleSubmitMagnets)
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/resume", s.handleResumeTask)
	s.mux.HandleFunc("GET /api/v1/settings/unpack", s.handleGetUnpack)
	s.mux.HandleFunc("PUT /api/v1/settings/unpack", s.handlePutUnpack)
	s.mux.HandleFunc("POST /api/v1/workbench/scan", s.handleWorkbenchScan)
	s.mux.HandleFunc("POST /api/v1/workbench/execute", s.handleWorkbenchExecute)
	s.mux.HandleFunc("POST /api/v1/extract/cloud", s.handleCloudExtract)
	s.mux.HandleFunc("GET /api/v1/settings/gitplan", s.handleGetGitPlan)
	s.mux.HandleFunc("PUT /api/v1/settings/gitplan", s.handlePutGitPlan)
	s.mux.HandleFunc("POST /api/v1/plans/encode-txt", s.handleEncodeTxtTree)
	s.mux.HandleFunc("POST /api/v1/plans/export-115", s.handleExport115Tree)
	s.mux.HandleFunc("POST /api/v1/plans/import", s.handleImportPlan)
	s.mux.HandleFunc("GET /api/v1/plans/git-list", s.handleGitPlanList)
	s.mux.HandleFunc("POST /api/v1/plans/git-pull", s.handleGitPlanPull)
	s.mux.HandleFunc("POST /api/v1/tasks/torrent", s.handleParseTorrent)
	s.mux.HandleFunc("POST /api/v1/tasks/retry-failed", s.handleRetryFailedTasks)
	s.mux.HandleFunc("POST /api/v1/tasks/clear", s.handleClearTasks)
	s.mux.HandleFunc("POST /api/v1/logs/clear", s.handleClearLogs)
	s.mux.HandleFunc("GET /api/v1/settings/sources", s.handleGetSources)
	s.mux.HandleFunc("PUT /api/v1/settings/sources", s.handlePutSources)
	s.mux.HandleFunc("GET /api/v1/settings/schedules", s.handleGetSchedules)
	s.mux.HandleFunc("PUT /api/v1/settings/schedules", s.handlePutSchedules)
	s.mux.HandleFunc("GET /api/v1/settings/folding", s.handleGetFolding)
	s.mux.HandleFunc("PUT /api/v1/settings/folding", s.handlePutFolding)
	s.mux.HandleFunc("GET /api/v1/settings/telegram", s.handleGetTelegram)
	s.mux.HandleFunc("PUT /api/v1/settings/telegram", s.handlePutTelegram)
	s.mux.HandleFunc("POST /api/v1/settings/telegram/test", s.handleTestTelegram)
	s.mux.HandleFunc("GET /api/v1/settings/webhook", s.handleGetWebhook)
	s.mux.HandleFunc("PUT /api/v1/settings/webhook", s.handlePutWebhook)
	s.mux.HandleFunc("POST /api/v1/settings/webhook/test", s.handleTestWebhook)
	s.mux.HandleFunc("GET /api/v1/settings/tokens", s.handleListTokens)
	s.mux.HandleFunc("POST /api/v1/settings/tokens", s.handleCreateToken)
	s.mux.HandleFunc("DELETE /api/v1/settings/tokens/{id}", s.handleDeleteToken)

	fileServer := http.FileServer(http.FS(s.distFS))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "api route not found"})
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" || p == "index.html" {
			s.serveIndex(w)
			return
		}
		if _, err := fs.Stat(s.distFS, p); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}
		s.serveIndex(w)
	})
}

func (s *Server) serveIndex(w http.ResponseWriter) {
	raw, err := fs.ReadFile(s.distFS, "index.html")
	if err != nil {
		http.Error(w, "frontend dist not built", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func validateHTTPURL(raw string) (string, error) {
	ep := strings.TrimRight(strings.TrimSpace(raw), "/")
	if ep == "" {
		return "", nil
	}
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("无效的服务地址，仅支持 http:// 或 https://")
	}
	return ep, nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	s.mu.RLock()
	connected := s.client != nil
	rootCID := s.p115.CloudRootCID
	ocrEnabled := s.ocrClient != nil
	decryptErr := s.cookieDecryptErr
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"name":           "Loom",
		"version":        s.cfg.Version,
		"uptime_seconds": int64(time.Since(s.startedAt).Seconds()),
		"memory_mb":      fmt.Sprintf("%.1f", float64(m.Alloc)/(1024*1024)),
		"p115_connected": connected,
		"cloud_root_cid": rootCID,
		"ocr_enabled":          ocrEnabled,
		"cookie_decrypt_error": decryptErr,
	})
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"plugins": plugins.Catalog()})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	logs, err := s.store.ListLogs(r.Context(), 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": logs})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, unsub := s.bus.Subscribe()
	defer unsub()
	_, _ = fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true}\n\n")
	flusher.Flush()
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.bgCtx.Done():
			return
		case raw, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleGetP115(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	pc := s.p115
	decryptErr := s.cookieDecryptErr
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"has_cookie":     pc.HasCookie,
		"connected":      pc.HasCookie,
		"cloud_root_cid": pc.CloudRootCID,
		"scan_depth":           pc.ScanDepth,
		"cookie_decrypt_error": decryptErr,
	})
}

func (s *Server) handlePutP115(w http.ResponseWriter, r *http.Request) {
	var req P115Config
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	s.mu.RLock()
	cur := s.p115
	s.mu.RUnlock()

	if c := strings.TrimSpace(req.Cookie); c != "" {
		sealed, err := s.store.SealString(c)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		cur.CookieSealed = sealed
		cur.HasCookie = true
	}
	cur.Cookie = ""
	cur.CloudRootCID = strings.TrimSpace(req.CloudRootCID)
	if req.ScanDepth > 0 {
		cur.ScanDepth = req.ScanDepth
	}
	if err := s.store.SetJSON(r.Context(), "p115_config", cur); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.reloadP115(r.Context())
	s.store.AppendLog(r.Context(), "system", "info", "已更新 115 网盘连接配置")
	s.bus.Publish(events.Event{Type: "p115_updated", Topic: "system", Message: "已更新 115 网盘连接配置"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "connected": cur.HasCookie, "cloud_root_cid": cur.CloudRootCID})
}

func (s *Server) handleGetOCR(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	oc := s.ocrCfg
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, oc)
}

func (s *Server) handlePutOCR(w http.ResponseWriter, r *http.Request) {
	var req OCRConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	ep, err := validateHTTPURL(req.Endpoint)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	req.Endpoint = ep
	if err := s.store.SetJSON(r.Context(), "ocr_config", req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.reloadOCR(r.Context())
	s.store.AppendLog(r.Context(), "ocr", "info", "已更新独立 OCR 服务配置")
	s.bus.Publish(events.Event{Type: "ocr_updated", Topic: "ocr", Message: "已更新独立 OCR 服务配置"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ocr": req})
}

func (s *Server) handlePingOCR(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)
	ep, err := validateHTTPURL(req.Endpoint)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if ep == "" {
		s.mu.RLock()
		ep = s.ocrCfg.Endpoint
		s.mu.RUnlock()
	}
	if ep == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请先填写独立 OCR 服务地址（如 http://loom-ocr:8080）"})
		return
	}
	st, err := ocr.NewClient(ep, nil).Health(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	cid := strings.TrimSpace(r.URL.Query().Get("cid"))
	if cid == "" {
		cid = "0"
	}

	s.mu.RLock()
	c := s.client
	s.mu.RUnlock()
	if c == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先在「插件中心 → 115 网盘连接」配置有效 Cookie"})
		return
	}

	var pathParts []string
	if cid != "0" {
		if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err == nil {
			if parts, err := c.DirectoryPath(r.Context(), cid); err == nil {
				pathParts = parts
			}
		}
	}

	folders := make([]folderItem, 0, 32)
	offset := 0
	for pageNum := 0; pageNum < 5; pageNum++ {
		if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		page, err := c.Files(r.Context(), cid, offset)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		for _, f := range page.Files {
			if f.IsDir && f.FID != "" {
				folders = append(folders, folderItem{CID: f.FID, Name: f.Name})
			}
		}
		if page.NextOffset == nil || *page.NextOffset <= offset {
			break
		}
		offset = *page.NextOffset
	}
	writeJSON(w, http.StatusOK, map[string]any{"cid": cid, "path": pathParts, "folders": folders})
}

func (s *Server) handleGetRules(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.LoadRules(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": cfg})
}

func (s *Server) handlePutRules(w http.ResponseWriter, r *http.Request) {
	var cfg archive.RuleConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	cfg.Normalize()
	if cfg.CleanOptions.RegexRules != nil {
		for _, rx := range *cfg.CleanOptions.RegexRules {
			if strings.TrimSpace(rx.Pattern) != "" {
				if _, err := regexp.Compile(rx.Pattern); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("正则规则「%s」语法无效: %v", rx.Name, err)})
					return
				}
			}
		}
	}
	if err := s.store.SaveRules(r.Context(), cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "archive", "info", "已保存归档与清洗规则")
	s.bus.Publish(events.Event{Type: "rules_updated", Topic: "archive", Message: "已保存归档与清洗规则"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": cfg})
}

func (s *Server) handlePreviewRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string              `json:"name"`
		IsDir bool                `json:"is_dir"`
		Rules *archive.RuleConfig `json:"rules,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	cfg := archive.DefaultRuleConfig()
	if req.Rules != nil {
		cfg = *req.Rules
		cfg.Normalize()
	} else if loaded, err := s.store.LoadRules(r.Context()); err == nil {
		cfg = loaded
	}
	cleaned := archive.CleanNameWithOptions(req.Name, req.IsDir, "", cfg.StripPrefixes, cfg.CleanOptions)
	writeJSON(w, http.StatusOK, map[string]any{"input": req.Name, "cleaned": cleaned})
}

func (s *Server) handleInitCloudDirs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RootCID string `json:"root_cid"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)

	s.mu.RLock()
	client := s.client
	defaultRoot := s.p115.CloudRootCID
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置并保存 115 Cookie"})
		return
	}

	rootCID := strings.TrimSpace(req.RootCID)
	if rootCID == "" {
		rootCID = strings.TrimSpace(defaultRoot)
	}
	if rootCID == "" {
		rootCID = "0"
	}

	ensure := func(parent, name string) (string, error) {
		if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err != nil {
			return "", err
		}
		return client.EnsureFolder(r.Context(), parent, name)
	}

	offlineCID, err := ensure(rootCID, "离线下载")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "创建「离线下载」目录失败：" + err.Error()})
		return
	}
	extractCID, err := ensure(rootCID, "解压输出")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "创建「解压输出」目录失败：" + err.Error()})
		return
	}
	archiveCID, err := ensure(rootCID, "归档区")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "创建「归档区」目录失败：" + err.Error()})
		return
	}
	for _, sub := range []string{"原包留存", "异常待查", "历史归档"} {
		_, _ = ensure(archiveCID, sub)
	}

	// Bind 解压输出 to unpack default output & date-folding parent if unset (keep 归档分类库 for user selection).
	unpackCfg := s.loadUnpackConfig(r.Context())
	if strings.TrimSpace(unpackCfg.ExtractOutputCID) == "" {
		unpackCfg.ExtractOutputCID = extractCID
		_ = s.saveUnpackConfig(r.Context(), unpackCfg)
	}
	var foldCfg FoldingConfig
	_, _ = s.store.GetJSON(r.Context(), "folding_config", &foldCfg)
	if strings.TrimSpace(foldCfg.ParentCID) == "" {
		if foldCfg.KeepDays <= 0 {
			foldCfg.KeepDays = 7
		}
		if strings.TrimSpace(foldCfg.ArchiveTitle) == "" {
			foldCfg.ArchiveTitle = "历史归档"
		}
		foldCfg.ParentCID = extractCID
		foldCfg.ParentName = "解压输出"
		_ = s.store.SetJSON(r.Context(), "folding_config", foldCfg)
	}

	s.store.AppendLog(r.Context(), "p115", "info", fmt.Sprintf("已一键初始化 115 云目录（离线=%s，解压=%s，归档=%s）", offlineCID, extractCID, archiveCID))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"root_cid":    rootCID,
		"offline_cid": offlineCID,
		"extract_cid": extractCID,
		"archive_cid": archiveCID,
	})
}
