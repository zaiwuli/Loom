package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/plugins"
	"github.com/zaiwuli/Loom/internal/storage"
	"github.com/zaiwuli/Loom/internal/worker"
)

type P115Config struct {
	Cookie         string `json:"cookie,omitempty"`
	CookieSealed   string `json:"cookie_sealed,omitempty"`
	HasCookie      bool   `json:"has_cookie"`
	CloudRootCID   string `json:"cloud_root_cid"`
	CloudRootName  string `json:"cloud_root_name,omitempty"`
	OfflineCID     string `json:"offline_cid,omitempty"`
	OfflineName    string `json:"offline_name,omitempty"`
	OfflineDateDir *bool  `json:"offline_date_dir,omitempty"`
	ScanDepth      int    `json:"scan_depth"`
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
	bgWG      sync.WaitGroup

	mu                       sync.RWMutex
	client                   *p115.Client
	p115                     P115Config
	cookieDecryptErr         bool
	cloudExtractMu           sync.Mutex
	cloudExtractWake         chan struct{}
	cloudExtractParams       sync.Map
	cloudExtractRetries      sync.Map
	cloudExtractBackoffMu    sync.Mutex
	cloudExtractBackoffUntil time.Time
	cloudExtractSubmitter    func(ctx context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error)
	linkP115Override         linkP115Ops      // test seam for link/p115 handlers; nil in production
	offlineSubmitOverride    offlineSubmitOps // test seam for offline submission/resume; nil in production
	offlineDateNow           func() time.Time // test seam for current time; defaults to time.Now
	offlineDateMu            sync.Mutex
	offlineDateLoaded        bool
	offlineDateFolders       map[string]string
	notifyOverride           func(category string, msg notifyMessage) // test seam for notification dispatch; nil in production
	localExtract115Enqueuer  func(ctx context.Context, p localExtract115Params) (storage.Task, int, error)
	localExtractEngine       *extract.Engine
	localDownloadClient      *http.Client
	localExtractMu           sync.Mutex
	localExtractSem          chan struct{}
	sorterLinkMu             sync.Mutex
	taskCancels              sync.Map
	monitorStoreMu           sync.Mutex
	httpClient               *http.Client
	cidMetaMu                sync.Mutex
	cidMetaCache             map[string]cachedCIDMeta
	apiTokensMu              sync.RWMutex
	apiTokensCached          bool
	apiTokens                []APITokenRecord
	barkWin                  barkWindowState
	idemp                    idempCache
	uiSessionToken           string
	allowLoopbackLinks       bool
	mux                      *http.ServeMux
}

func generateRandomSessionToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("loom-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func NewServer(cfg config.Config, st *storage.Store, bus *events.Bus, distFS fs.FS) *Server {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	s := &Server{
		cfg:                 cfg,
		store:               st,
		bus:                 bus,
		gateway:             p115.NewGateway(350 * time.Millisecond),
		gov:                 p115.NewGovernorWithLimits(cfg.P115HourlyLimit, cfg.P115DailyLimit),
		bgCtx:               context.Background(),
		distFS:              distFS,
		startedAt:           time.Now(),
		cloudExtractWake:    make(chan struct{}, 1),
		localExtractEngine:  extract.NewEngine(),
		localDownloadClient: &http.Client{Timeout: 15 * time.Minute},
		localExtractSem:     make(chan struct{}, 20),
		httpClient:          &http.Client{Timeout: 30 * time.Second},
		uiSessionToken:      generateRandomSessionToken(),
		mux:                 http.NewServeMux(),
	}
	s.runExtractOnlyMigration(context.Background())
	s.initCircuitPersistence(context.Background())
	s.reloadP115(context.Background())
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.wrapMiddlewares(s.mux) }

// newNoRedirectClient builds an outbound HTTP client that refuses redirects so
// secrets or headers are never forwarded to another host.
func newNoRedirectClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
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

func (s *Server) getBgCtx() context.Context {
	s.mu.RLock()
	ctx := s.bgCtx
	s.mu.RUnlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (s *Server) safeGo(name string, fn func()) {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("loom goroutine panic [%s]: %v\n%s", name, rec, string(debug.Stack()))
				s.store.AppendLog(context.Background(), "system", "error", fmt.Sprintf("后台任务异常恢复 [%s]: %v", name, rec))
			}
		}()
		fn()
	}()
}

func (s *Server) StartBackground(ctx context.Context) {
	s.mu.Lock()
	s.bgCtx = ctx
	s.mu.Unlock()
	_, _ = s.store.FailOrphanedLocalExtractTasks(ctx)
	_, _ = s.store.RequeueOrphanedCloudExtractSubmissions(ctx)
	poller := worker.NewPoller(pollerStoreAdapter{store: s.store}, s.bus, s.gateway, func() worker.OfflineClient {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.client == nil {
			return nil
		}
		return s.client
	}, 20*time.Second)
	poller.SetOnTaskEvent(s.onPollerTaskEvent)
	s.safeGo("offline_poller", func() { poller.Run(ctx) })
	s.startCloudExtractQueueWorker(ctx)
	s.startLocalMonitor(ctx)
	s.startTelegramBotPoller(ctx)
	s.startLogPruner(ctx)
}

func (s *Server) startLogPruner(ctx context.Context) {
	s.safeGo("log_pruner", func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.store.PruneLogs(ctx); err != nil && ctx.Err() == nil {
					log.Printf("loom prune logs failed: %v", err)
				}
			}
		}
	})
}

func (s *Server) StopBackground() {
	s.barkWin.mu.Lock()
	s.barkWin.stopped = true
	if s.barkWin.timer != nil {
		s.barkWin.timer.Stop()
		s.barkWin.timer = nil
	}
	s.barkWin.mu.Unlock()
	s.taskCancels.Range(func(key, val any) bool {
		if fn, ok := val.(context.CancelFunc); ok {
			fn()
		}
		s.taskCancels.Delete(key)
		return true
	})
	done := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		log.Printf("loom StopBackground timed out waiting for background workers")
	}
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
				if s.gateway != nil {
					c.AcquireHook = func(ctx context.Context) error {
						if prio, ok := p115.PriorityFromCtx(ctx); ok {
							return s.gateway.Acquire(ctx, prio)
						}
						return nil
					}
				}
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

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/plugins", s.handlePlugins)
	s.mux.HandleFunc("GET /api/v1/events", s.handleSSE)
	s.mux.HandleFunc("GET /api/v1/logs", s.handleLogs)
	s.mux.HandleFunc("POST /api/v1/logs/clear", s.handleClearLogs)
	s.mux.HandleFunc("GET /api/v1/settings/p115", s.handleGetP115)
	s.mux.HandleFunc("PUT /api/v1/settings/p115", s.handlePutP115)
	s.mux.HandleFunc("GET /api/v1/p115/folders", s.handleListFolders)
	s.mux.HandleFunc("POST /api/v1/p115/init-dirs", s.handleInitCloudDirs)
	s.mux.HandleFunc("GET /api/v1/local/status", s.handleLocalStatus)
	s.mux.HandleFunc("GET /api/v1/local/folders", s.handleLocalFolders)
	s.mux.HandleFunc("POST /api/v1/local/init-dirs", s.handleInitLocalDirs)
	s.mux.HandleFunc("GET /api/v1/settings/paths", s.handleGetPathsCenter)
	s.mux.HandleFunc("PUT /api/v1/settings/paths", s.handlePutPathsCenter)
	s.mux.HandleFunc("GET /api/v1/settings/unpack", s.handleGetUnpack)
	s.mux.HandleFunc("PUT /api/v1/settings/unpack", s.handlePutUnpack)
	s.mux.HandleFunc("GET /api/v1/settings/sources", s.handleGetSources)
	s.mux.HandleFunc("PUT /api/v1/settings/sources", s.handlePutSources)
	s.mux.HandleFunc("GET /api/v1/settings/handoff", s.handleGetHandoffConfig)
	s.mux.HandleFunc("PUT /api/v1/settings/handoff", s.handlePutHandoffConfig)
	s.mux.HandleFunc("GET /api/v1/handoff/manifests", s.handleListHandoffManifests)
	s.mux.HandleFunc("GET /api/v1/handoff/manifests/{id}", s.handleGetHandoffManifest)
	s.mux.HandleFunc("GET /api/v1/handoff/status", s.handleHandoffStatus)
	s.mux.HandleFunc("GET /api/v1/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/v1/tasks/magnet", s.handleSubmitMagnets)
	s.mux.HandleFunc("POST /api/v1/offline/import", s.handleSubmitMagnets)
	s.mux.HandleFunc("POST /api/115/offline/import", s.handleSubmitMagnets)
	s.mux.HandleFunc("POST /api/v1/tasks/torrent", s.handleParseTorrent)
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/resume", s.handleResumeTask)
	s.mux.HandleFunc("POST /api/v1/tasks/retry-failed", s.handleRetryFailedTasks)
	s.mux.HandleFunc("POST /api/v1/tasks/clear", s.handleClearTasks)
	s.mux.HandleFunc("POST /api/v1/extract/cloud", s.handleCloudExtract)
	s.mux.HandleFunc("POST /api/v1/extract/local", s.handleLocalExtract)
	s.mux.HandleFunc("POST /api/v1/extract/scan", s.handleExtractScan)
	s.mux.HandleFunc("POST /api/v1/extract/peek", s.handleExtractPeek)
	s.mux.HandleFunc("POST /api/v1/extract/local-path", s.handleExtractLocalPath)
	s.mux.HandleFunc("GET /api/v1/maintenance/cache", s.handleGetCacheStatus)
	s.mux.HandleFunc("POST /api/v1/maintenance/cache/clear", s.handleClearCache)
	s.mux.HandleFunc("GET /api/v1/maintenance/legacy-export", s.handleGetLegacyExport)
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
	s.mux.HandleFunc("GET /api/v1/settings/sorter-link", s.handleGetSorterLink)
	s.mux.HandleFunc("PUT /api/v1/settings/sorter-link", s.handlePutSorterLink)
	s.mux.HandleFunc("POST /api/v1/settings/sorter-link/pair", s.handlePairWithSorter)
	s.mux.HandleFunc("POST /api/v1/link/handshake", s.handleLinkHandshake)
	s.mux.HandleFunc("GET /api/v1/link/tasks", s.handleLinkTasks)
	s.mux.HandleFunc("POST /api/v1/link/task-sorted", s.handleLinkTaskSorted)
	s.mux.HandleFunc("GET /api/v1/link/p115/files", s.handleLinkP115Files)
	s.mux.HandleFunc("POST /api/v1/link/p115/ensure-folder", s.handleLinkP115EnsureFolder)
	s.mux.HandleFunc("POST /api/v1/link/p115/move", s.handleLinkP115Move)
	s.mux.HandleFunc("POST /api/v1/link/p115/rename", s.handleLinkP115Rename)
	s.mux.HandleFunc("POST /api/v1/link/p115/delete", s.handleLinkP115Delete)
	s.mux.HandleFunc("GET /api/v1/link/p115/status", s.handleLinkP115Status)
	s.mux.HandleFunc("POST /api/v1/link/notify-send", s.handleLinkNotifySend)

	fileServer := http.FileServer(http.FS(s.distFS))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "接口地址不存在"})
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
	if s.uiSessionToken != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     "loom_ui_session",
			Value:    s.uiSessionToken,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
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

func isBlockedSSRFHost(host string, allowLoopback bool) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return true
	}
	if h == "metadata.google.internal" {
		return true
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return !allowLoopback
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	if ip == nil {
		return false
	}
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if ip.IsLoopback() {
		return !allowLoopback
	}
	return false
}

func validateHTTPURL(raw string) (string, error) {
	return validateHTTPURLCore(raw, false, true)
}

func validateHTTPURLWithOptions(raw string, allowLoopback bool) (string, error) {
	return validateHTTPURLCore(raw, allowLoopback, false)
}

func validateHTTPURLCore(raw string, allowLoopback, allowQuery bool) (string, error) {
	ep := strings.TrimSpace(raw)
	if !allowQuery {
		ep = strings.TrimRight(ep, "/")
	}
	if ep == "" {
		return "", nil
	}
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("无效的服务地址，仅支持 http:// 或 https://")
	}
	if u.User != nil || u.Fragment != "" {
		return "", fmt.Errorf("服务地址不允许包含内嵌凭据或片段")
	}
	if !allowQuery && u.RawQuery != "" {
		return "", fmt.Errorf("服务地址不允许包含查询参数")
	}
	if isBlockedSSRFHost(u.Hostname(), allowLoopback) {
		return "", fmt.Errorf("不允许指向回环或云元数据地址：%s", u.Hostname())
	}
	return ep, nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	dbErr := s.store.Ping(r.Context())
	dbOK := dbErr == nil
	s.mu.RLock()
	connected := s.client != nil
	rootCID := s.p115.CloudRootCID
	decryptErr := s.cookieDecryptErr
	s.mu.RUnlock()
	risk := s.gov.Status(time.Now())
	linkCfg, _ := s.loadSorterLinkConfig(r.Context())
	sorterLinked := linkCfg.Enabled && strings.TrimSpace(linkCfg.SorterURL) != ""
	statusCode := http.StatusOK
	if !dbOK {
		statusCode = http.StatusServiceUnavailable
	}
	writeJSON(w, statusCode, map[string]any{
		"ok":                   dbOK,
		"db_ok":                dbOK,
		"name":                 "Loom",
		"version":              s.cfg.Version,
		"uptime_seconds":       int64(time.Since(s.startedAt).Seconds()),
		"memory_mb":            fmt.Sprintf("%.1f", float64(m.Alloc)/(1024*1024)),
		"p115_connected":       connected,
		"cloud_root_cid":       rootCID,
		"cookie_decrypt_error": decryptErr,
		"p115_risk":            risk,
		"sorter_linked":        sorterLinked,
		"sorter_url":           linkCfg.SorterURL,
	})
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	statuses := map[string]map[string]string{}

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

	sorterCfg, _ := s.loadSorterLinkConfig(ctx)
	if sorterCfg.Enabled && strings.TrimSpace(sorterCfg.SorterURL) != "" {
		statuses["sorter_link"] = map[string]string{"state": "active", "label": "已双向配对"}
	} else {
		statuses["sorter_link"] = map[string]string{"state": "off", "label": "未配对"}
	}

	writeJSON(w, http.StatusOK, map[string]any{"plugins": plugins.Catalog(), "statuses": statuses})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	logs, err := s.store.ListLogs(r.Context(), 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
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
		"offline_date_dir":     pc.OfflineDateDir == nil || *pc.OfflineDateDir,
		"scan_depth":           pc.ScanDepth,
		"cookie_decrypt_error": decryptErr,
	})
}

func (s *Server) handlePutP115(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cookie         string  `json:"cookie"`
		CloudRootCID   *string `json:"cloud_root_cid"`
		CloudRootName  *string `json:"cloud_root_name"`
		OfflineCID     *string `json:"offline_cid"`
		OfflineName    *string `json:"offline_name"`
		OfflineDateDir *bool   `json:"offline_date_dir"`
		ScanDepth      int     `json:"scan_depth"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
		return
	}
	s.mu.RLock()
	cur := s.p115
	s.mu.RUnlock()

	cookieUpdated := false
	if c := strings.TrimSpace(req.Cookie); c != "" {
		sealed, err := s.store.SealString(c)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
			return
		}
		cur.CookieSealed = sealed
		cur.HasCookie = true
		cookieUpdated = true
	}
	cur.Cookie = ""
	if req.CloudRootCID != nil {
		cur.CloudRootCID = strings.TrimSpace(*req.CloudRootCID)
		if cur.CloudRootCID == "" {
			cur.CloudRootName = ""
		} else if req.CloudRootName != nil && strings.TrimSpace(*req.CloudRootName) != "" {
			cur.CloudRootName = strings.TrimSpace(*req.CloudRootName)
		}
	}
	if req.OfflineCID != nil && strings.TrimSpace(*req.OfflineCID) != "" {
		cur.OfflineCID = strings.TrimSpace(*req.OfflineCID)
		if req.OfflineName != nil && strings.TrimSpace(*req.OfflineName) != "" {
			cur.OfflineName = strings.TrimSpace(*req.OfflineName)
		}
	}
	if req.OfflineDateDir != nil {
		cur.OfflineDateDir = boolPtr(*req.OfflineDateDir)
	}
	if req.ScanDepth > 0 {
		cur.ScanDepth = req.ScanDepth
	}
	if err := s.store.SetJSON(r.Context(), "p115_config", cur); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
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
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": humanizeError(err)})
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
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeError(err)})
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
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": humanizeError(err)})
			return
		}
		page, err := c.Files(r.Context(), cid, offset)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeError(err)})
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

func (s *Server) handleInitCloudDirs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RootCID  string `json:"root_cid"`
		RootName string `json:"root_name"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)

	s.mu.RLock()
	defaultRoot := strings.TrimSpace(s.p115.CloudRootCID)
	defaultName := s.p115.CloudRootName
	s.mu.RUnlock()

	ops := s.getLinkP115Ops()
	if ops == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置并保存 115 Cookie"})
		return
	}

	// "一键初始化目录" is an explicit apply action: the root carried by the
	// request wins over the stored one, and the three ensured folders become
	// the active defaults even when they were configured before (re-running
	// after changing the root must repoint offline/extract/archive dirs).
	rootCID := strings.TrimSpace(req.RootCID)
	if rootCID == "" {
		rootCID = defaultRoot
	}
	if rootCID == "" {
		rootCID = "0"
	}
	rootName := strings.TrimSpace(req.RootName)
	if rootName == "" && rootCID == defaultRoot {
		rootName = defaultName
	}

	ctx := p115.WithPriority(r.Context(), p115.P0Interactive)
	ensure := func(name string) (string, error) {
		return ops.EnsureFolder(ctx, rootCID, name)
	}

	offlineCID, err := ensure("离线下载")
	if err != nil {
		writeInitCloudDirsError(w, "离线下载", err)
		return
	}
	extractCID, err := ensure("解压输出")
	if err != nil {
		writeInitCloudDirsError(w, "解压输出", err)
		return
	}
	origArchiveCID, err := ensure("原包留存")
	if err != nil {
		writeInitCloudDirsError(w, "原包留存", err)
		return
	}

	s.mu.Lock()
	s.p115.CloudRootCID = rootCID
	s.p115.CloudRootName = rootName
	s.p115.OfflineCID = offlineCID
	s.p115.OfflineName = "离线下载"
	p115Copy := s.p115
	s.mu.Unlock()
	if err := s.store.SetJSON(r.Context(), "p115_config", p115Copy); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}

	unpackCfg := s.loadUnpackConfig(r.Context())
	unpackCfg.ExtractOutputCID = extractCID
	unpackCfg.ExtractOutputName = "解压输出"
	unpackCfg.OriginalArchiveCID = origArchiveCID
	unpackCfg.ClearOriginalArchive = false
	if err := s.saveUnpackConfig(r.Context(), unpackCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}

	s.store.AppendLog(r.Context(), "p115", "info", fmt.Sprintf("已一键初始化 115 解压工作目录（根=%s，离线=%s，解压输出=%s，原包留存=%s）", rootCID, offlineCID, extractCID, origArchiveCID))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"root_cid":             rootCID,
		"root_name":            rootName,
		"offline_cid":          offlineCID,
		"extract_cid":          extractCID,
		"original_archive_cid": origArchiveCID,
	})
}

func writeInitCloudDirsError(w http.ResponseWriter, folder string, err error) {
	if errors.Is(err, p115.ErrCooldownActive) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "115 风控冷却中，请稍后再试"})
		return
	}
	writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeErrorText("创建「" + folder + "」目录失败：" + err.Error())})
}
