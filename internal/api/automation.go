package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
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
			{Label: "详情", Value: detail},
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
			{Label: "失败原因", Value: detail},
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
	payload map[string]any
	exp     time.Time
}

type idempCache struct {
	mu    sync.Mutex
	items map[string]idempEntry
}

func (c *idempCache) Get(key string) (map[string]any, bool) {
	if key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		return nil, false
	}
	ent, ok := c.items[key]
	if !ok || time.Now().After(ent.exp) {
		delete(c.items, key)
		return nil, false
	}
	return ent.payload, true
}

func (c *idempCache) Set(key string, payload map[string]any) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[string]idempEntry)
	}
	now := time.Now()
	if len(c.items) > 200 {
		for k, v := range c.items {
			if now.After(v.exp) {
				delete(c.items, k)
			}
		}
	}
	c.items[key] = idempEntry{payload: payload, exp: now.Add(10 * time.Minute)}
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
