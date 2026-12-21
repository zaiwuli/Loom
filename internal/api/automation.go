package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
	"github.com/zaiwuli/Loom/internal/worker"
)

// wrapMiddlewares wraps the HTTP mux with panic recovery and Bearer token auth for external API calls.
func (s *Server) wrapMiddlewares(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("loom http panic on %s %s: %v", r.Method, r.URL.Path, rec)
				s.store.AppendLog(r.Context(), "system", "error", fmt.Sprintf("接口异常恢复：%s %s (%v)", r.Method, r.URL.Path, rec))
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "服务内部异常，请查看运行日志"})
			}
		}()

		// Enforce Bearer token or HttpOnly SameSite=Strict UI session cookie on /api/* routes.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/v1/health" && !strings.HasPrefix(r.URL.Path, "/api/v1/bark/") && !strings.HasPrefix(r.URL.Path, "/api/v1/link/") {
			// Reject browser simple-request CSRF content types on state-changing API endpoints.
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
				ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
				if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "text/plain") {
					writeJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "仅接受 application/json 或 multipart/form-data 请求"})
					return
				}
			}

			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			tokens := s.loadAPITokensCached(r.Context())
			hasUISession := s.hasValidUISession(r)
			hasLinkSecret := strings.HasPrefix(r.URL.Path, "/api/v1/handoff/") && s.verifyIncomingSorterSecret(r)

			if authHeader != "" {
				if !validateBearerToken(authHeader, tokens) {
					writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "未授权：请提供有效的 Authorization: Bearer <token>"})
					return
				}
			} else if len(tokens) > 0 && !hasUISession && !hasLinkSecret {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "未授权：请提供有效的 Authorization: Bearer <token>"})
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) hasValidUISession(r *http.Request) bool {
	if s.uiSessionToken == "" {
		return false
	}
	c, err := r.Cookie("loom_ui_session")
	if err != nil || c == nil || c.Value == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.uiSessionToken)) == 1
}

func (s *Server) loadAPITokensCached(ctx context.Context) []APITokenRecord {
	s.apiTokensMu.RLock()
	if s.apiTokensCached {
		out := s.apiTokens
		s.apiTokensMu.RUnlock()
		return out
	}
	s.apiTokensMu.RUnlock()

	var tokens []APITokenRecord
	_, _ = s.store.GetJSON(ctx, "api_tokens", &tokens)
	s.apiTokensMu.Lock()
	s.apiTokens = tokens
	s.apiTokensCached = true
	s.apiTokensMu.Unlock()
	return tokens
}

func (s *Server) invalidateAPITokensCache() {
	s.apiTokensMu.Lock()
	s.apiTokens = nil
	s.apiTokensCached = false
	s.apiTokensMu.Unlock()
}

func validateBearerToken(header string, tokens []APITokenRecord) bool {
	if !strings.HasPrefix(strings.ToLower(header), "bearer ") {
		return false
	}
	raw := strings.TrimSpace(header[7:])
	if raw == "" || len(tokens) == 0 {
		return false
	}
	sum := sha256.Sum256([]byte(raw))
	h := hex.EncodeToString(sum[:])
	for _, t := range tokens {
		if t.Hash != "" && subtle.ConstantTimeCompare([]byte(strings.ToLower(t.Hash)), []byte(strings.ToLower(h))) == 1 {
			return true
		}
	}
	return false
}

// onPollerTaskEvent wires Poller completion/failure callbacks to notifications, post-extract original handling, and Handoff manifests.
func (s *Server) onPollerTaskEvent(ctx context.Context, t worker.TaskItem, status, detail string) {
	if status == "done" {
		if t.Kind == "extract" {
			s.handlePostExtractOriginal(ctx, t)
			parts := strings.Split(t.SourceURI, "|")
			dateDir := ""
			trigger := "manual"
			if len(parts) >= 4 {
				dateDir = strings.TrimSpace(parts[3])
			}
			if len(parts) >= 5 && strings.TrimSpace(parts[4]) != "" {
				trigger = strings.TrimSpace(parts[4])
			}
			unpackCfg := s.loadUnpackConfig(ctx)
			if unpackCfg.SquashRoot == nil || *unpackCfg.SquashRoot {
				if _, sqErr := s.squashCloudExtractRoot(ctx, t.TargetCID, t.Title); sqErr != nil {
					s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云端解压自动提层失败（%s）：%v", t.Title, sqErr))
				}
			}
			manifestID := s.emitCloudHandoffManifest(ctx, t.ID, trigger, t.Title, t.TargetCID, dateDir, unpackCfg.OriginalAction)
			s.clearCloudExtractBackoff()
			s.wakeCloudExtractQueue()
			s.notifySorterTaskDone(ctx, t, detail, manifestID)
		} else {
			s.handleOfflineAutoExtract(ctx, t)
			s.notifySorterTaskDone(ctx, t, detail, "")
		}
		doneMsg := notifyMessage{Icon: "✅", Title: "任务完成", Fields: []notifyField{
			{Label: "任务名称", Value: t.Title, Code: true},
			{Label: "详情", Value: humanizeErrorText(detail)},
		}}
		if t.Kind == "extract" {
			doneMsg.Icon = "📦"
			doneMsg.Title = "解压完成"
		}
		s.notifyEventFields(ctx, "done", doneMsg)
	} else if status == "failed" {
		if t.Kind == "extract" {
			parts := strings.Split(t.SourceURI, "|")
			p := cloudExtractParams{
				FileName: strings.TrimPrefix(strings.TrimSpace(t.Title), "云端解压："),
			}
			if len(parts) >= 1 {
				p.Pickcode = strings.TrimSpace(parts[0])
			}
			if len(parts) >= 2 {
				p.FID = strings.TrimSpace(parts[1])
			}
			if len(parts) >= 3 {
				p.SourceCID = strings.TrimSpace(parts[2])
			}
			if localID, ok := s.tryFallbackCloudToLocalExtract(ctx, p, "115 云端解压失败自动兜底"); ok {
				detail += fmt.Sprintf("（已自动转入本地 7zz 下载解压队列，任务 #%d）", localID)
				_, _ = s.store.TransitionTaskStatus(ctx, t.ID, []string{"failed"}, "failed", t.Stage, detail)
				s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压失败，已自动转本地 7zz 兜底（任务 #%d）", localID)})
			}
			s.clearCloudExtractBackoff()
			s.wakeCloudExtractQueue()
		}
		s.notifyEventFields(ctx, "failed", notifyMessage{Icon: "❌", Title: "任务失败", Fields: []notifyField{
			{Label: "任务名称", Value: t.Title, Code: true},
			{Label: "失败原因", Value: humanizeErrorText(detail)},
		}})
	}
}

// handleOfflineAutoExtract automatically discovers newly downloaded archives and triggers cloud extraction.
func (s *Server) handleOfflineAutoExtract(ctx context.Context, t worker.TaskItem) {
	unpackCfg := s.loadUnpackConfig(ctx)
	if unpackCfg.AutoExtractOffline != nil && !*unpackCfg.AutoExtractOffline {
		return
	}
	targetCID := strings.TrimSpace(t.TargetCID)
	if targetCID == "" || targetCID == "0" {
		return
	}
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client != nil {
		client.InvalidateDirCache(targetCID)
	}
	cands, _, err := s.scanCloudArchivesShallow(ctx, targetCID, p115.P1ActiveTask, 2, 12)
	if err != nil || len(cands) == 0 {
		return
	}
	submitted := 0
	for _, c := range cands {
		if c.Pickcode == "" {
			continue
		}
		if c.Route == extract.RouteLocal7zz {
			if _, code, lerr := s.enqueueLocalExtractFrom115(ctx, localExtract115Params{
				Pickcode:  c.Pickcode,
				FID:       c.FID,
				SourceCID: c.SourceCID,
				FileName:  c.Name,
				Trigger:   "offline_chain",
				Reason:    "离线接力自动路由至本地 7zz",
			}); lerr == nil {
				submitted++
			} else if code != http.StatusConflict {
				s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("离线接力推送本地 7zz 失败（%s）：%v", c.Name, lerr))
			}
			continue
		}
		if c.Route != extract.RouteCloud115 {
			continue
		}
		res, err := s.enqueueCloudExtract(ctx, cloudExtractParams{
			Pickcode:          c.Pickcode,
			FID:               c.FID,
			SourceCID:         c.SourceCID,
			FileName:          c.Name,
			Trigger:           "offline_chain",
			FallbackToSource:  true,
			SkipIfDone:        true,
			TaskDetailDefault: "离线完成后自动接力 115 云端解压，后台自动追踪进度",
			TaskDetailDateFmt: "离线接力解压至 %s 日期目录，后台自动追踪进度",
			EmitLogAndEvent:   false,
		})
		if err == nil {
			if !res.Deduped {
				submitted++
			}
		} else if p115.IsFatalRiskError(err) {
			break
		}
	}
	if submitted > 0 {
		msg := fmt.Sprintf("离线任务「%s」完成后已自动接力提交 %d 个压缩包云解压", t.Title, submitted)
		s.store.AppendLog(ctx, "extract", "info", msg)
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
	}
}

type idempEntry struct {
	RequestHash string         `json:"request_hash"`
	Payload     map[string]any `json:"payload"`
	ExpiresAt   time.Time      `json:"expires_at"`
}

type idempFlight struct {
	requestHash string
	done        chan struct{}
	payload     map[string]any
	err         error
}

type idempCache struct {
	mu      sync.Mutex
	items   map[string]idempEntry
	flights map[string]*idempFlight
}

const (
	idempTTL        = 10 * time.Minute
	idempMaxEntries = 512
	idempMaxFlights = 128
)

var (
	errIdempotencyKeyReuse   = errors.New("IDEMPOTENCY_KEY_REUSED_WITH_DIFFERENT_REQUEST")
	errIdempotencyBusy       = errors.New("IDEMPOTENCY_CAPACITY_REACHED")
	errIdempotencyCacheRead  = errors.New("IDEMPOTENCY_CACHE_READ_FAILED")
	errIdempotencyInProgress = errors.New("IDEMPOTENCY_REQUEST_STILL_IN_PROGRESS")
	errIdempotencyStore      = errors.New("IDEMPOTENCY_STORE_FAILED")
	errIdempotencyUncertain  = errors.New("IDEMPOTENCY_RESULT_UNCERTAIN")
)

type idempStore interface {
	ReserveIdempotency(ctx context.Context, keyHash, requestHash string, expiresAt int64, maxRecords int) (storage.IdempotencyRecord, bool, error)
	CompleteIdempotency(ctx context.Context, keyHash, requestHash string, payload any, expiresAt int64) error
	DeleteIdempotency(ctx context.Context, keyHash, requestHash string) error
}

// Do coalesces concurrent requests with the same key and payload, rejects key
// reuse for a different payload, and persists completed responses across restarts.
func (c *idempCache) Do(ctx context.Context, key, requestHash string, store *storage.Store, fn func() (map[string]any, error)) (map[string]any, error) {
	if store == nil {
		return c.doWithStore(ctx, key, requestHash, nil, fn)
	}
	return c.doWithStore(ctx, key, requestHash, store, fn)
}

func (c *idempCache) doWithStore(ctx context.Context, key, requestHash string, store idempStore, fn func() (map[string]any, error)) (map[string]any, error) {
	if key == "" {
		return fn()
	}

	c.mu.Lock()
	if c.items == nil {
		c.items = make(map[string]idempEntry)
	}
	if c.flights == nil {
		c.flights = make(map[string]*idempFlight)
	}
	c.pruneLocked(time.Now())
	if ent, ok := c.items[key]; ok {
		c.mu.Unlock()
		if ent.RequestHash != requestHash {
			return nil, errIdempotencyKeyReuse
		}
		return ent.Payload, nil
	}
	if flight, ok := c.flights[key]; ok {
		if flight.requestHash != requestHash {
			c.mu.Unlock()
			return nil, errIdempotencyKeyReuse
		}
		done := flight.done
		c.mu.Unlock()
		select {
		case <-done:
			return flight.payload, flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if len(c.flights) >= idempMaxFlights {
		c.mu.Unlock()
		return nil, errIdempotencyBusy
	}
	flight := &idempFlight{requestHash: requestHash, done: make(chan struct{})}
	c.flights[key] = flight
	c.mu.Unlock()

	finish := func(payload map[string]any, err error) {
		c.mu.Lock()
		delete(c.flights, key)
		flight.payload = payload
		flight.err = err
		close(flight.done)
		c.mu.Unlock()
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			finish(nil, errIdempotencyUncertain)
			panic(recovered)
		}
	}()

	if store == nil {
		finish(nil, errIdempotencyStore)
		return nil, errIdempotencyStore
	}
	expiresAt := time.Now().Add(idempTTL)
	record, reserved, err := store.ReserveIdempotency(ctx, key, requestHash, expiresAt.Unix(), idempMaxEntries)
	if err != nil {
		if errors.Is(err, storage.ErrIdempotencyCapacity) {
			finish(nil, errIdempotencyBusy)
			return nil, errIdempotencyBusy
		}
		wrapped := fmt.Errorf("%w: %v", errIdempotencyStore, err)
		finish(nil, wrapped)
		return nil, wrapped
	}
	if !reserved {
		if record.RequestHash != requestHash {
			finish(nil, errIdempotencyKeyReuse)
			return nil, errIdempotencyKeyReuse
		}
		if record.Status != "completed" {
			finish(nil, errIdempotencyInProgress)
			return nil, errIdempotencyInProgress
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(record.Response), &payload); err != nil {
			wrapped := fmt.Errorf("%w: %v", errIdempotencyCacheRead, err)
			finish(nil, wrapped)
			return nil, wrapped
		}
		c.mu.Lock()
		c.items[key] = idempEntry{RequestHash: requestHash, Payload: payload, ExpiresAt: time.Unix(record.ExpiresAt, 0)}
		c.pruneLocked(time.Now())
		c.mu.Unlock()
		finish(payload, nil)
		return payload, nil
	}

	payload, runErr := fn()
	if runErr != nil {
		if err := store.DeleteIdempotency(ctx, key, requestHash); err != nil {
			log.Printf("loom release idempotency reservation failed: %v", err)
		}
		finish(nil, runErr)
		return nil, runErr
	}
	expiresAt = time.Now().Add(idempTTL)
	if err := store.CompleteIdempotency(ctx, key, requestHash, payload, expiresAt.Unix()); err != nil {
		// Keep the durable reservation in progress if saving the response failed.
		// A retry then cannot duplicate a side effect whose result is uncertain.
		log.Printf("loom complete idempotency record failed: %v", err)
		if logger, ok := store.(interface {
			AppendLog(context.Context, string, string, string)
		}); ok {
			logger.AppendLog(ctx, "idempotency", "warn", fmt.Sprintf("幂等响应持久化失败，将保留处理中预留以防重复提交：%v", err))
		}
	}
	c.mu.Lock()
	c.items[key] = idempEntry{RequestHash: requestHash, Payload: payload, ExpiresAt: expiresAt}
	c.pruneLocked(time.Now())
	c.mu.Unlock()
	finish(payload, nil)
	return payload, nil
}

func (c *idempCache) pruneLocked(now time.Time) {
	for key, ent := range c.items {
		if !now.Before(ent.ExpiresAt) {
			delete(c.items, key)
		}
	}
	if len(c.items) <= idempMaxEntries {
		return
	}
	type expiring struct {
		key string
		exp time.Time
	}
	oldest := make([]expiring, 0, len(c.items))
	for key, ent := range c.items {
		oldest = append(oldest, expiring{key: key, exp: ent.ExpiresAt})
	}
	sort.Slice(oldest, func(i, j int) bool { return oldest[i].exp.Before(oldest[j].exp) })
	for _, ent := range oldest[:len(c.items)-idempMaxEntries] {
		delete(c.items, ent.key)
	}
}

// handlePostExtractOriginal moves or deletes the original archive after cloud extraction succeeds.
func (s *Server) handlePostExtractOriginal(ctx context.Context, t worker.TaskItem) {
	parts := strings.Split(t.SourceURI, "|")
	if len(parts) < 3 {
		return
	}
	origFID := strings.TrimSpace(parts[1])
	origSrcCID := strings.TrimSpace(parts[2])
	if origFID == "" || origSrcCID == "" {
		return
	}
	unpackCfg := s.loadUnpackConfig(ctx)
	if unpackCfg.OriginalAction == "keep" {
		return
	}
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return
	}
	if unpackCfg.OriginalAction == "delete" {
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err == nil {
			if err := client.BatchDelete(ctx, origSrcCID, []string{origFID}); err != nil {
				s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("解压后删除原包失败（%s）：%v", t.Title, err))
			} else {
				s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("解压完成后已按策略删除原包：%s", t.Title))
			}
		}
		return
	}
	// Default: archive -> move into 原包留存/YYYY-MM-DD
	archiveRoot := strings.TrimSpace(unpackCfg.OriginalArchiveCID)
	if archiveRoot == "" {
		s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("原包处置为「移入原包留存」，但未配置原包留存目录 CID，已跳过移动：%s", t.Title))
		return
	}
	today := time.Now().Format("2006-01-02")
	if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
		return
	}
	dayCID, err := client.EnsureFolder(ctx, archiveRoot, today)
	if err != nil || dayCID == "" {
		s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("创建原包留存日期目录失败：%v", err))
		return
	}
	if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
		return
	}
	if err := client.BatchMove(ctx, origSrcCID, []string{origFID}, dayCID); err != nil {
		s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("原包移入「原包留存/%s」失败：%v", today, err))
	} else {
		s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("原压缩包已移入「原包留存/%s」：%s", today, t.Title))
	}
}
