package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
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
	Cookie        string `json:"cookie,omitempty"`
	CookieSealed  string `json:"cookie_sealed,omitempty"`
	HasCookie     bool   `json:"has_cookie"`
	CloudRootCID  string `json:"cloud_root_cid"`
	CloudRootName string `json:"cloud_root_name,omitempty"`
	OfflineCID    string `json:"offline_cid,omitempty"`
	OfflineName   string `json:"offline_name,omitempty"`
	ScanDepth     int    `json:"scan_depth"`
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
	localExtractMu   sync.Mutex
	localExtractSem  chan struct{}
	taskCancels      sync.Map
	monitorStoreMu   sync.Mutex
	httpClient       *http.Client
	pluginMgr        *plugins.Manager
	workbenchExecMu  sync.Mutex
	exportDirMu      sync.Mutex
	foldingMu        sync.Mutex
	schedulesMu      sync.Mutex
	schedRunMu       sync.Mutex
	cidMetaMu        sync.Mutex
	cidMetaCache     map[string]cachedCIDMeta
	apiTokensMu      sync.RWMutex
	apiTokensCached  bool
	apiTokens        []APITokenRecord
	barkWin          barkWindowState
	idemp            idempCache
	mux              *http.ServeMux
}

func NewServer(cfg config.Config, st *storage.Store, bus *events.Bus, distFS fs.FS) *Server {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	s := &Server{
		cfg:       cfg,
		store:     st,
		bus:       bus,
		gateway:   p115.NewGateway(350 * time.Millisecond),
		gov:       p115.NewGovernor(0),
		bgCtx:     context.Background(),
		distFS:    distFS,
		startedAt:       time.Now(),
		localExtractSem: make(chan struct{}, 20),
		httpClient:      &http.Client{Timeout: 30 * time.Second},
		pluginMgr:       plugins.NewDefaultManager(),
		mux:             http.NewServeMux(),
	}
	s.initCircuitPersistence(context.Background())
	s.reloadP115(context.Background())
	s.reloadOCR(context.Background())
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.wrapMiddlewares(s.mux) }

// Implement plugins.Host so modular built-in plugins remain decoupled from Server internals.
func (s *Server) Store() *storage.Store { return s.store }
func (s *Server) Bus() *events.Bus      { return s.bus }
func (s *Server) WriteJSON(w http.ResponseWriter, code int, v any) { writeJSON(w, code, v) }
func (s *Server) DecodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes)).Decode(dst)
}

// StartBackground launches Loom's background 115 offline poller until ctx is canceled.
type pollerStoreAdapter struct{ store *storage.Store }

func (a pollerStoreAdapter) ListActiveOfflineTasks(ctx context.Context) ([]worker.TaskItem, error) {
	rows, err := a.store.ListActiveOfflineTasks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]worker.TaskItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, worker.TaskItem{ID: r.ID, Kind: r.Kind, Title: r.Title, Status: r.Status, Stage: r.Stage, Identity: r.Identity, SourceURI: r.SourceURI, TargetCID: r.TargetCID})
	}
	return out, nil
}
func (a pollerStoreAdapter) TransitionTaskStatus(ctx context.Context, id int64, allowedFrom []string, status, stage, detail string) (bool, error) {
	return a.store.TransitionTaskStatus(ctx, id, allowedFrom, status, stage, detail)
}
func (a pollerStoreAdapter) AppendLog(ctx context.Context, topic, level, msg string) {
	a.store.AppendLog(ctx, topic, level, msg)
}

type cachedCIDMeta struct {
	path        []string
	breadcrumbs []p115.PathSegment
	expiresAt   time.Time
	negative    bool
}

func (s *Server) StartBackground(ctx context.Context) {
	s.bgCtx = ctx
	_, _ = s.store.FailOrphanedLocalExtractTasks(ctx)
	poller := worker.NewPoller(pollerStoreAdapter{store: s.store}, s.bus, s.gateway, func() worker.OfflineClient {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.client == nil {
			return nil
		}
		return s.client
	}, 20*time.Second)
	poller.SetOnTaskEvent(s.onPollerTaskEvent)
	poller.Start(ctx)
	s.startAutomation(ctx)
	s.startLocalMonitor(ctx)
	s.startTelegramBotPoller(ctx)
	s.pluginMgr.StartBackground(ctx, s)
}

func (s *Server) StopBackground() {
	s.barkWin.mu.Lock()
	if s.barkWin.timer != nil {
		s.barkWin.timer.Stop()
		s.barkWin.timer = nil
	}
	s.barkWin.mu.Unlock()
}

type persistedCircuitState struct {
	UntilUnix int64  `json:"until_unix"`
	Code      string `json:"code"`
}

func (s *Server) initCircuitPersistence(ctx context.Context) {
	var saved persistedCircuitState
	if ok, err := s.store.GetJSON(ctx, "p115_circuit_state", &saved); err == nil && ok && saved.UntilUnix > time.Now().Unix() {
		until := time.Unix(saved.UntilUnix, 0)
		s.gov.RestoreCircuit(until, saved.Code)
		s.gateway.TriggerCooldown(time.Until(until))
	}
	s.gov.SetOnCircuit(func(until time.Time, code string) {
		_ = s.store.SetJSON(context.Background(), "p115_circuit_state", persistedCircuitState{
			UntilUnix: until.Unix(),
			Code:      code,
		})
	})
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
			// Auto-migrate legacy plaintext cookie to AES-256-GCM sealed storage.
			if sealed, sealErr := s.store.SealString(plainCookie); sealErr == nil {
				pc.CookieSealed = sealed
				pc.Cookie = ""
				pc.HasCookie = true
				_ = s.store.SetJSON(ctx, "p115_config", pc)
			}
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
	s.mux.HandleFunc("GET /api/v1/local/status", s.handleLocalStatus)
	s.mux.HandleFunc("GET /api/v1/local/folders", s.handleLocalFolders)
	s.mux.HandleFunc("POST /api/v1/local/init-dirs", s.handleInitLocalDirs)
	s.mux.HandleFunc("GET /api/v1/settings/paths", s.handleGetPathsCenter)
	s.mux.HandleFunc("PUT /api/v1/settings/paths", s.handlePutPathsCenter)
	s.mux.HandleFunc("POST /api/v1/p115/init-dirs", s.handleInitCloudDirs)
	s.mux.HandleFunc("GET /api/v1/rules", s.handleGetRules)
	s.mux.HandleFunc("PUT /api/v1/rules", s.handlePutRules)
	s.mux.HandleFunc("POST /api/v1/rules/preview", s.handlePreviewRule)
	s.mux.HandleFunc("GET /api/v1/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/v1/tasks/magnet", s.handleSubmitMagnets)
	s.mux.HandleFunc("POST /api/v1/offline/import", s.handleSubmitMagnets)
	s.mux.HandleFunc("POST /api/115/offline/import", s.handleSubmitMagnets)
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/resume", s.handleResumeTask)
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/mark-organized", s.handleMarkTaskOrganized)
	s.mux.HandleFunc("GET /api/v1/settings/unpack", s.handleGetUnpack)
	s.mux.HandleFunc("PUT /api/v1/settings/unpack", s.handlePutUnpack)
	s.mux.HandleFunc("POST /api/v1/workbench/scan", s.handleWorkbenchScan)
	s.mux.HandleFunc("POST /api/v1/workbench/execute", s.handleWorkbenchExecute)
	s.mux.HandleFunc("POST /api/v1/extract/cloud", s.handleCloudExtract)
	s.mux.HandleFunc("POST /api/v1/extract/local", s.handleLocalExtract)
	s.mux.HandleFunc("POST /api/v1/extract/scan", s.handleExtractScan)
	s.mux.HandleFunc("POST /api/v1/extract/peek", s.handleExtractPeek)
	s.mux.HandleFunc("POST /api/v1/extract/local-path", s.handleExtractLocalPath)
	s.mux.HandleFunc("GET /api/v1/workbench/snapshot", s.handleGetWorkbenchSnapshot)
	s.mux.HandleFunc("POST /api/v1/workbench/recompute", s.handleRecomputeWorkbench)
	s.mux.HandleFunc("GET /api/v1/workbench/undo-runs", s.handleListUndoRuns)
	s.mux.HandleFunc("POST /api/v1/workbench/undo-runs/{id}/rollback", s.handleRollbackUndoRun)
	s.mux.HandleFunc("GET /api/v1/output-index/stats", s.handleGetOutputIndexStats)
	s.mux.HandleFunc("POST /api/v1/output-index/sync", s.handleSyncOutputIndex)
	s.mux.HandleFunc("GET /api/v1/maintenance/cache", s.handleGetCacheStatus)
	s.mux.HandleFunc("POST /api/v1/maintenance/cache/clear", s.handleClearCache)
	s.mux.HandleFunc("GET /api/v1/settings/gitplan", s.handleGetGitPlan)
	s.mux.HandleFunc("PUT /api/v1/settings/gitplan", s.handlePutGitPlan)
	s.mux.HandleFunc("POST /api/v1/plans/encode-txt", s.handleEncodeTxtTree)
	s.mux.HandleFunc("POST /api/v1/plans/export-115", s.handleExport115Tree)
	s.mux.HandleFunc("POST /api/v1/plans/import", s.handleImportPlan)
	s.mux.HandleFunc("POST /api/v1/plans/resolve-items", s.handleResolvePlanItems)
	s.mux.HandleFunc("POST /api/v1/rules/apply-patch", s.handleApplyRulePatch)
	s.mux.HandleFunc("GET /api/v1/plans/git-list", s.handleGitPlanList)
	s.mux.HandleFunc("POST /api/v1/plans/git-pull", s.handleGitPlanPull)
	s.mux.HandleFunc("POST /api/v1/plans/git-push-tree", s.handleGitPushTree)
	s.mux.HandleFunc("POST /api/v1/plans/git-delete", s.handleGitDelete)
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
	s.mux.HandleFunc("POST /api/v1/folding/run", s.handleRunFolding)
	s.mux.HandleFunc("GET /api/v1/settings/bark-trigger", s.handleGetBarkTrigger)
	s.mux.HandleFunc("PUT /api/v1/settings/bark-trigger", s.handlePutBarkTrigger)
	s.mux.HandleFunc("POST /api/v1/settings/bark-trigger/test", s.handleTestBarkTrigger)
	s.mux.HandleFunc("POST /api/v1/bark/push", s.handleBarkPush)
	s.mux.HandleFunc("GET /api/v1/bark/{device_key}", s.handleBarkKey)
	s.mux.HandleFunc("POST /api/v1/bark/{device_key}", s.handleBarkKey)
	s.mux.HandleFunc("GET /api/v1/bark/{device_key}/{rest...}", s.handleBarkWildcard)
	s.mux.HandleFunc("POST /api/v1/bark/{device_key}/{rest...}", s.handleBarkWildcard)
	s.mux.HandleFunc("GET /api/v1/settings/telegram", s.handleGetTelegram)
	s.mux.HandleFunc("PUT /api/v1/settings/telegram", s.handlePutTelegram)
	s.mux.HandleFunc("POST /api/v1/settings/telegram/test", s.handleTestTelegram)
	s.mux.HandleFunc("GET /api/v1/settings/webhook", s.handleGetWebhook)
	s.mux.HandleFunc("PUT /api/v1/settings/webhook", s.handlePutWebhook)
	s.mux.HandleFunc("POST /api/v1/settings/webhook/test", s.handleTestWebhook)
	s.mux.HandleFunc("GET /api/v1/settings/tokens", s.handleListTokens)
	s.mux.HandleFunc("POST /api/v1/settings/tokens", s.handleCreateToken)
	s.mux.HandleFunc("DELETE /api/v1/settings/tokens/{id}", s.handleDeleteToken)
	s.pluginMgr.RegisterAllRoutes(s.mux, s)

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
	ctx := r.Context()
	statuses := map[string]map[string]string{}

	var scheds []archive.ScheduleConfig
	_, _ = s.store.GetJSON(ctx, "schedules_config", &scheds)
	enSched := 0
	for _, sc := range scheds {
		if sc.Enabled {
			enSched++
		}
	}
	if enSched > 0 {
		statuses["schedules"] = map[string]string{"state": "active", "label": fmt.Sprintf("运行中 %d 条", enSched)}
	} else {
		statuses["schedules"] = map[string]string{"state": "off", "label": "未启用"}
	}

	var foldCfg FoldingConfig
	_, _ = s.store.GetJSON(ctx, "folding_config", &foldCfg)
	foldCfg = normalizeFoldingConfig(foldCfg)
	if foldCfg.Enabled {
		label := fmt.Sprintf("保留近 %d 天", foldCfg.KeepDays)
		if len(foldCfg.Targets) > 0 {
			label = fmt.Sprintf("保留近 %d 天 · %d 个目录", foldCfg.KeepDays, len(foldCfg.Targets))
		}
		statuses["folding"] = map[string]string{"state": "active", "label": label}
	} else {
		statuses["folding"] = map[string]string{"state": "off", "label": "未启用"}
	}

	tgCfg, tgTok := s.loadTelegramConfig(ctx)
	if tgCfg.Enabled && tgTok != "" {
		statuses["telegram"] = map[string]string{"state": "active", "label": "已启用推送"}
	} else {
		statuses["telegram"] = map[string]string{"state": "off", "label": "未启用"}
	}

	whCfg, _ := s.loadWebhookConfig(ctx)
	if whCfg.Enabled && whCfg.URL != "" {
		statuses["webhook"] = map[string]string{"state": "active", "label": whCfg.Preset + " 已启用"}
	} else {
		statuses["webhook"] = map[string]string{"state": "off", "label": "未启用"}
	}

	var toks []APITokenRecord
	_, _ = s.store.GetJSON(ctx, "api_tokens", &toks)
	if len(toks) > 0 {
		statuses["api"] = map[string]string{"state": "active", "label": fmt.Sprintf("%d 枚令牌", len(toks))}
	} else {
		statuses["api"] = map[string]string{"state": "idle", "label": "局域网免鉴权"}
	}

	barkCfg := s.loadBarkTriggerConfig(ctx)
	if barkCfg.Enabled {
		statuses["bark_trigger"] = map[string]string{"state": "active", "label": fmt.Sprintf("已启用 · %ds窗口", barkCfg.WindowSec)}
	} else {
		statuses["bark_trigger"] = map[string]string{"state": "off", "label": "未启用"}
	}

	var undoRuns []UndoRunRecord
	_, _ = s.store.GetJSON(ctx, "workbench_undo_runs", &undoRuns)
	availUndo := 0
	for _, u := range undoRuns {
		if !u.RolledBack {
			availUndo++
		}
	}
	if availUndo > 0 {
		statuses["undo_history"] = map[string]string{"state": "active", "label": fmt.Sprintf("可还原 %d 次", availUndo)}
	} else if len(undoRuns) > 0 {
		statuses["undo_history"] = map[string]string{"state": "idle", "label": fmt.Sprintf("共 %d 条记录", len(undoRuns))}
	} else {
		statuses["undo_history"] = map[string]string{"state": "off", "label": "暂无记录"}
	}

	for k, v := range s.pluginMgr.Statuses(ctx, s) {
		statuses[k] = v
	}
	writeJSON(w, http.StatusOK, map[string]any{"plugins": s.pluginMgr.Catalog(), "statuses": statuses})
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
		"has_cookie":           pc.HasCookie,
		"connected":            pc.HasCookie,
		"cloud_root_cid":       pc.CloudRootCID,
		"cloud_root_name":      pc.CloudRootName,
		"offline_cid":          pc.OfflineCID,
		"offline_name":         pc.OfflineName,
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

	cookieUpdated := false
	if c := strings.TrimSpace(req.Cookie); c != "" {
		sealed, err := s.store.SealString(c)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		cur.CookieSealed = sealed
		cur.HasCookie = true
		cookieUpdated = true
	}
	cur.Cookie = ""
	cur.CloudRootCID = strings.TrimSpace(req.CloudRootCID)
	if cur.CloudRootCID == "" {
		cur.CloudRootName = ""
	} else if strings.TrimSpace(req.CloudRootName) != "" {
		cur.CloudRootName = strings.TrimSpace(req.CloudRootName)
	}
	if strings.TrimSpace(req.OfflineCID) != "" {
		cur.OfflineCID = strings.TrimSpace(req.OfflineCID)
		if strings.TrimSpace(req.OfflineName) != "" {
			cur.OfflineName = strings.TrimSpace(req.OfflineName)
		}
	} else if req.OfflineCID == "" && req.OfflineName == "" && strings.TrimSpace(req.CloudRootCID) != "" {
		// Preserve existing OfflineCID unless explicitly cleared.
	}
	if req.ScanDepth > 0 {
		cur.ScanDepth = req.ScanDepth
	}
	if err := s.store.SetJSON(r.Context(), "p115_config", cur); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if cookieUpdated {
		s.gov.ResetCircuit()
		s.gateway.ResetCooldown()
		_ = s.store.SetJSON(r.Context(), "p115_circuit_state", persistedCircuitState{})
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
	breadcrumbs := []p115.PathSegment{{CID: "0", Name: "115 根目录"}}

	if r.URL.Query().Get("meta_only") == "1" {
		if cid == "0" {
			writeJSON(w, http.StatusOK, map[string]any{"cid": cid, "path": pathParts, "breadcrumbs": breadcrumbs, "folders": []folderItem{}})
			return
		}
		now := time.Now()
		s.cidMetaMu.Lock()
		if s.cidMetaCache != nil {
			if entry, ok := s.cidMetaCache[cid]; ok && now.Before(entry.expiresAt) {
				s.cidMetaMu.Unlock()
				if entry.negative {
					writeJSON(w, http.StatusBadGateway, map[string]any{"error": "目录反查暂不可用（冷却中）"})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"cid": cid, "path": entry.path, "breadcrumbs": entry.breadcrumbs, "folders": []folderItem{}})
				return
			}
		}
		s.cidMetaMu.Unlock()

		if err := s.gateway.Acquire(r.Context(), p115.P2Background); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		crumbs, err := c.DirectoryBreadcrumbs(r.Context(), cid)
		if err != nil {
			s.cidMetaMu.Lock()
			if s.cidMetaCache == nil {
				s.cidMetaCache = make(map[string]cachedCIDMeta)
			}
			s.cidMetaCache[cid] = cachedCIDMeta{negative: true, expiresAt: time.Now().Add(5 * time.Minute)}
			s.cidMetaMu.Unlock()
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		if len(crumbs) > 0 {
			breadcrumbs = crumbs
			for _, seg := range crumbs {
				if seg.CID != "0" {
					pathParts = append(pathParts, seg.Name)
				}
			}
		}
		s.cidMetaMu.Lock()
		if s.cidMetaCache == nil {
			s.cidMetaCache = make(map[string]cachedCIDMeta)
		}
		if len(s.cidMetaCache) >= 512 {
			for k, v := range s.cidMetaCache {
				if time.Now().After(v.expiresAt) {
					delete(s.cidMetaCache, k)
				}
			}
		}
		s.cidMetaCache[cid] = cachedCIDMeta{
			path:        append([]string(nil), pathParts...),
			breadcrumbs: append([]p115.PathSegment(nil), breadcrumbs...),
			expiresAt:   time.Now().Add(30 * time.Minute),
		}
		s.cidMetaMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"cid": cid, "path": pathParts, "breadcrumbs": breadcrumbs, "folders": []folderItem{}})
		return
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
		if pageNum == 0 && len(page.Breadcrumbs) > 0 {
			breadcrumbs = page.Breadcrumbs
			for _, seg := range page.Breadcrumbs {
				if seg.CID != "0" {
					pathParts = append(pathParts, seg.Name)
				}
			}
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
	writeJSON(w, http.StatusOK, map[string]any{"cid": cid, "path": pathParts, "breadcrumbs": breadcrumbs, "folders": folders})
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
	origArchiveCID, _ := ensure(archiveCID, "原包留存")
	_, _ = ensure(archiveCID, "异常待查")
	_, _ = ensure(archiveCID, "历史归档")

	// Persist 离线下载 into p115_config so page refresh retains offline target.
	s.mu.Lock()
	if strings.TrimSpace(s.p115.OfflineCID) == "" {
		s.p115.OfflineCID = offlineCID
		s.p115.OfflineName = "离线下载"
	}
	p115Copy := s.p115
	s.mu.Unlock()
	_ = s.store.SetJSON(r.Context(), "p115_config", p115Copy)

	// Bind 解压输出 & 原包留存 to unpack_config and date-folding parent (keep 归档分类库 for user selection).
	unpackCfg := s.loadUnpackConfig(r.Context())
	unpackChanged := false
	if strings.TrimSpace(unpackCfg.ExtractOutputCID) == "" {
		unpackCfg.ExtractOutputCID = extractCID
		unpackCfg.ExtractOutputName = "解压输出"
		unpackChanged = true
	}
	if strings.TrimSpace(unpackCfg.OriginalArchiveCID) == "" && origArchiveCID != "" {
		unpackCfg.OriginalArchiveCID = origArchiveCID
		unpackChanged = true
	}
	if unpackChanged {
		_ = s.saveUnpackConfig(r.Context(), unpackCfg)
	}
	var foldCfg FoldingConfig
	_, _ = s.store.GetJSON(r.Context(), "folding_config", &foldCfg)
	foldCfg = normalizeFoldingConfig(foldCfg)
	if len(foldCfg.Targets) == 0 {
		foldCfg.Targets = []FoldingTarget{{CID: extractCID, Name: "解压输出"}}
		foldCfg = normalizeFoldingConfig(foldCfg)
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
