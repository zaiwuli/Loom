package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/worker"
)

var reStrictDateDir = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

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

		// Enforce Bearer token auth on all /api/* routes (including /api/115/offline/import) when tokens exist.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/v1/health" && !strings.HasPrefix(r.URL.Path, "/api/v1/bark/") {
			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			tokens := s.loadAPITokensCached(r.Context())

			secFetch := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
			isSameOriginUI := strings.EqualFold(secFetch, "same-origin") || (secFetch == "" && isSameHostHeader(r))
			if authHeader != "" || (len(tokens) > 0 && !isSameOriginUI) {
				if !validateBearerToken(authHeader, tokens) {
					writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "未授权：请提供有效的 Authorization: Bearer <token>"})
					return
				}
			}
		}

		next.ServeHTTP(w, r)
	})
}

func isSameHostHeader(r *http.Request) bool {
	reqHosts := make([]string, 0, 2)
	if h := strings.TrimSpace(r.Host); h != "" {
		reqHosts = append(reqHosts, h)
	}
	if xf := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xf != "" {
		if first := strings.TrimSpace(strings.Split(xf, ",")[0]); first != "" {
			reqHosts = append(reqHosts, first)
		}
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	referer := strings.TrimSpace(r.Header.Get("Referer"))
	for _, raw := range []string{origin, referer} {
		if raw == "" {
			continue
		}
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			for _, h := range reqHosts {
				if strings.EqualFold(u.Host, h) {
					return true
				}
			}
		}
	}
	// Modern browsers (including iOS Safari / PWA) send Sec-Fetch-Site: same-origin even when Referer is stripped.
	if origin == "" && strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "same-origin") {
		return true
	}
	return false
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

// onPollerTaskEvent wires Poller completion/failure callbacks to notifications and post-extract original handling.
func (s *Server) onPollerTaskEvent(ctx context.Context, t worker.TaskItem, status, detail string) {
	if status == "done" {
		if t.Kind == "extract" {
			s.handlePostExtractOriginal(ctx, t)
		} else {
			s.handleOfflineAutoExtract(ctx, t)
		}
		s.notifyEvent(ctx, "done", "Loom 任务完成", fmt.Sprintf("%s\n%s", t.Title, detail))
	} else if status == "failed" {
		s.notifyEvent(ctx, "failed", "Loom 任务失败告警", fmt.Sprintf("%s\n%s", t.Title, detail))
	}
}

// handleOfflineAutoExtract automatically discovers newly downloaded archives and triggers cloud extraction.
func (s *Server) handleOfflineAutoExtract(ctx context.Context, t worker.TaskItem) {
	unpackCfg := s.loadUnpackConfig(ctx)
	if unpackCfg.AutoExtractOffline != nil && !*unpackCfg.AutoExtractOffline {
		return
	}
	targetCID := strings.TrimSpace(t.TargetCID)
	if targetCID == "" {
		return
	}
	items, err := s.scanWorkbenchItemsWithPriority(ctx, targetCID, p115.P1ActiveTask)
	if err != nil || len(items) == 0 {
		return
	}
	submitted := 0
	for _, it := range items {
		if it.BundleKind == archive.BundleArchive && it.ExtractRoute == extract.RouteCloud115 && it.Pickcode != "" {
			if err := s.submitCloudExtractAuto(ctx, it); err == nil {
				submitted++
				if submitted >= 5 {
					break
				}
			}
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
	// Default: archive -> move into 归档区/原包留存/YYYY-MM-DD
	archiveRoot := strings.TrimSpace(unpackCfg.OriginalArchiveCID)
	if archiveRoot == "" {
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

// startAutomation runs periodic Cron schedules and Date Directory Auto-Folding once per minute.
func (s *Server) startAutomation(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		var lastFoldDay string
		lastSchedMinute := ""
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				func() {
					defer func() {
						if r := recover(); r != nil {
							log.Printf("loom automation tick panic: %v", r)
						}
					}()
					minKey := now.Format("2006-01-02 15:04")
					if minKey != lastSchedMinute {
						lastSchedMinute = minKey
						if s.schedRunMu.TryLock() {
							runAt := now
							go func() {
								defer s.schedRunMu.Unlock()
								defer func() {
									if r := recover(); r != nil {
										log.Printf("loom schedule run panic: %v", r)
									}
								}()
								s.runDueSchedules(ctx, runAt)
							}()
						}
					}
					dayKey := now.Format("2006-01-02")
					if now.Hour() == 4 && now.Minute() >= 45 && lastFoldDay != dayKey {
						lastFoldDay = dayKey
						go func() {
							defer func() {
								if r := recover(); r != nil {
									log.Printf("loom folding run panic: %v", r)
								}
							}()
							_, _ = s.executeDateFolding(ctx)
						}()
					}
				}()
			}
		}
	}()
}

// executeDateFolding moves expired YYYY-MM-DD folders from each target directory into <ArchiveTitle>/YYYY年/YYYY-MM/.
func (s *Server) executeDateFolding(ctx context.Context) (int, error) {
	if !s.foldingMu.TryLock() {
		return 0, fmt.Errorf("日期目录折叠正在执行中，请稍后再试")
	}
	defer s.foldingMu.Unlock()

	cfg := FoldingConfig{KeepDays: 7, CleanEmpty: true, ArchiveTitle: "历史归档"}
	_, _ = s.store.GetJSON(ctx, "folding_config", &cfg)
	cfg = normalizeFoldingConfig(cfg)
	if !cfg.Enabled || len(cfg.Targets) == 0 {
		return 0, nil
	}
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return 0, fmt.Errorf("未连接 115 网盘")
	}
	if cfg.DestMode == "unified" && cfg.DestRootCID == "" {
		return 0, fmt.Errorf("统一总目录模式下未配置目标收纳目录")
	}
	cutoff := time.Now().AddDate(0, 0, -cfg.KeepDays).Format("2006-01-02")
	archiveTitle := cfg.ArchiveTitle
	moved := 0
	var firstErr error
	var unifiedRootCID string
	multiTargets := len(cfg.Targets) > 1
	folderCache := make(map[string]string)

	ensureCachedFolder := func(parentCID, name string) (string, error) {
		k := parentCID + "/" + name
		if cid, ok := folderCache[k]; ok {
			return cid, nil
		}
		if err := s.gateway.Acquire(ctx, p115.P2Background); err != nil {
			return "", err
		}
		cid, err := client.EnsureFolder(ctx, parentCID, name)
		if err != nil {
			return "", err
		}
		folderCache[k] = cid
		return cid, nil
	}

	for _, target := range cfg.Targets {
		var targetFiles []p115.CloudFile
		var targetBreadcrumbs []p115.PathSegment
		offset := 0
		var listErr error
		for pageIdx := 0; pageIdx < 30; pageIdx++ {
			if err := s.gateway.Acquire(ctx, p115.P2Background); err != nil {
				return moved, err
			}
			page, err := client.Files(ctx, target.CID, offset)
			if err != nil {
				listErr = err
				break
			}
			if pageIdx == 0 && len(page.Breadcrumbs) > 0 {
				targetBreadcrumbs = page.Breadcrumbs
			}
			targetFiles = append(targetFiles, page.Files...)
			if page.NextOffset == nil || *page.NextOffset <= offset {
				break
			}
			offset = *page.NextOffset
		}
		if listErr != nil {
			s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("日期目录折叠读取父目录 %s 失败：%v", target.CID, listErr))
			if firstErr == nil {
				firstErr = listErr
			}
			if p115.IsFatalRiskError(listErr) {
				return moved, listErr
			}
			continue
		}

		// Group expired YYYY-MM-DD folders by YYYY-MM so each month uses a single BatchMove (<= 50/batch).
		byMonth := make(map[string][]p115.CloudFile)
		var monthOrder []string
		for _, f := range targetFiles {
			if !f.IsDir || !reStrictDateDir.MatchString(f.Name) || f.Name >= cutoff {
				continue
			}
			ym := f.Name[:7]
			if _, exists := byMonth[ym]; !exists {
				monthOrder = append(monthOrder, ym)
			}
			byMonth[ym] = append(byMonth[ym], f)
		}
		if len(monthOrder) == 0 {
			continue
		}

		var histRootCID string
		if cfg.DestMode == "unified" {
			if unifiedRootCID == "" {
				if strings.EqualFold(cfg.DestRootName, archiveTitle) && cfg.DestRootCID != target.CID {
					unifiedRootCID = cfg.DestRootCID
				} else {
					var err error
					unifiedRootCID, err = ensureCachedFolder(cfg.DestRootCID, archiveTitle)
					if err != nil {
						s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("日期目录折叠创建统一目录「%s」失败：%v", archiveTitle, err))
						if firstErr == nil {
							firstErr = err
						}
						if p115.IsFatalRiskError(err) {
							return moved, err
						}
						continue
					}
				}
			}
			if multiTargets {
				srcLabel := strings.TrimSpace(target.Name)
				if srcLabel == "" && len(targetBreadcrumbs) > 0 {
					srcLabel = strings.TrimSpace(targetBreadcrumbs[len(targetBreadcrumbs)-1].Name)
				}
				if srcLabel == "" {
					if err := s.gateway.Acquire(ctx, p115.P2Background); err == nil {
						if crumbs, perr := client.DirectoryBreadcrumbs(ctx, target.CID); perr == nil && len(crumbs) > 0 {
							srcLabel = strings.TrimSpace(crumbs[len(crumbs)-1].Name)
						}
					}
				}
				if srcLabel == "" {
					srcLabel = target.CID
				}
				var err error
				histRootCID, err = ensureCachedFolder(unifiedRootCID, srcLabel)
				if err != nil {
					s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("日期目录折叠创建来源子目录「%s」失败：%v", srcLabel, err))
					if firstErr == nil {
						firstErr = err
					}
					if p115.IsFatalRiskError(err) {
						return moved, err
					}
					continue
				}
			} else {
				histRootCID = unifiedRootCID
			}
		} else {
			var err error
			histRootCID, err = ensureCachedFolder(target.CID, archiveTitle)
			if err != nil {
				s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("日期目录折叠创建「%s」失败（父目录 %s）：%v", archiveTitle, target.CID, err))
				if firstErr == nil {
					firstErr = err
				}
				if p115.IsFatalRiskError(err) {
					return moved, err
				}
				continue
			}
		}

		for _, ymFolder := range monthOrder {
			group := byMonth[ymFolder]
			yearFolder := ymFolder[:4] + "年"
			yCID, err := ensureCachedFolder(histRootCID, yearFolder)
			if err != nil {
				s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("日期目录折叠创建年份目录「%s」失败：%v", yearFolder, err))
				if firstErr == nil {
					firstErr = err
				}
				if p115.IsFatalRiskError(err) {
					return moved, err
				}
				continue
			}
			mCID, err := ensureCachedFolder(yCID, ymFolder)
			if err != nil {
				s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("日期目录折叠创建月份目录「%s」失败：%v", ymFolder, err))
				if firstErr == nil {
					firstErr = err
				}
				if p115.IsFatalRiskError(err) {
					return moved, err
				}
				continue
			}
			fids := make([]string, 0, len(group))
			for _, f := range group {
				fids = append(fids, f.FID)
			}
			for start := 0; start < len(fids); start += 50 {
				end := start + 50
				if end > len(fids) {
					end = len(fids)
				}
				chunk := fids[start:end]
				if err := s.gateway.Acquire(ctx, p115.P2Background); err != nil {
					return moved, err
				}
				if err := client.BatchMove(ctx, target.CID, chunk, mCID); err != nil {
					s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("日期目录折叠批量移动 %d 个「%s」目录失败：%v", len(chunk), ymFolder, err))
					if firstErr == nil {
						firstErr = err
					}
					if p115.IsFatalRiskError(err) {
						return moved, err
					}
				} else {
					moved += len(chunk)
				}
			}
		}
	}
	if moved > 0 {
		msg := fmt.Sprintf("日期目录自动折叠完成：已从 %d 个父目录将 %d 个过期日期目录收纳进「%s」", len(cfg.Targets), moved, archiveTitle)
		s.store.AppendLog(ctx, "archive", "info", msg)
		s.bus.Publish(events.Event{Type: "folding_done", Topic: "archive", Message: msg})
		s.notifyEvent(ctx, "archive", "Loom 日期目录折叠完成", msg)
	} else if firstErr != nil {
		return 0, firstErr
	}
	return moved, nil
}

func (s *Server) handleRunFolding(w http.ResponseWriter, r *http.Request) {
	moved, err := s.executeDateFolding(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "moved": moved})
}

type scheduleRunUpdate struct {
	lastRunAt   int64
	lastStatus  string
	lastSummary string
}

func (s *Server) runDueSchedules(ctx context.Context, now time.Time) {
	s.schedulesMu.Lock()
	var list []archive.ScheduleConfig
	_, _ = s.store.GetJSON(ctx, "schedules_config", &list)
	s.schedulesMu.Unlock()
	if len(list) == 0 {
		return
	}
	updates := make(map[string]scheduleRunUpdate)
	for i := range list {
		sc := &list[i]
		if !sc.Enabled || strings.TrimSpace(sc.TargetCID) == "" {
			continue
		}
		if !matchCron5(sc.CronExpr, now) {
			continue
		}
		items, err := s.scanWorkbenchItemsWithPriority(ctx, sc.TargetCID, p115.P2Background)
		if err != nil {
			updates[sc.ID] = scheduleRunUpdate{
				lastRunAt:   now.Unix(),
				lastStatus:  "failed",
				lastSummary: err.Error(),
			}
			s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("定时计划「%s」扫描失败：%v", sc.Name, err))
			s.notifyEvent(ctx, "failed", "Loom 定时归档失败", fmt.Sprintf("计划「%s」扫描失败：%v", sc.Name, err))
			continue
		}
		runStatus := "done"
		runSummary := fmt.Sprintf("扫描到 %d 项待整理资源（仅预览）", len(items))

		if sc.Policy == "auto_safe_only" && len(items) > 0 {
			maxAuto := sc.MaxAutoItems
			if maxAuto <= 0 || maxAuto > 50 {
				maxAuto = 50
			}
			safeItems := filterSafeScheduleItems(items, maxAuto)
			if len(safeItems) == 0 {
				runSummary = fmt.Sprintf("扫描到 %d 项，其中 0 项满足安全自动执行条件（需人工复核）", len(items))
			} else {
				execRes, _, execErr := s.executeWorkbenchPlan(ctx, workbenchExecuteRequest{
					SourceCID:    sc.TargetCID,
					OutputCID:    sc.OutputRootCID,
					ConfirmTrash: false,
					Items:        safeItems,
				})
				if execErr != nil {
					runStatus = "failed"
					runSummary = fmt.Sprintf("扫描到 %d 项，自动安全执行失败：%v", len(items), execErr)
					updates[sc.ID] = scheduleRunUpdate{
						lastRunAt:   now.Unix(),
						lastStatus:  runStatus,
						lastSummary: runSummary,
					}
					s.store.AppendLog(ctx, "archive", "warn", fmt.Sprintf("定时计划「%s」自动执行失败：%v", sc.Name, execErr))
					s.notifyEvent(ctx, "failed", "Loom 定时归档失败", fmt.Sprintf("计划「%s」：%s", sc.Name, runSummary))
					continue
				}
				succ, _ := execRes["succeeded"].(int)
				fail, _ := execRes["failed"].(int)
				skipped := len(items) - len(safeItems)
				runSummary = fmt.Sprintf("自动安全执行：成功 %d 项，失败 %d 项，跳过待复核/超限 %d 项", succ, fail, skipped)
			}
		}

		updates[sc.ID] = scheduleRunUpdate{
			lastRunAt:   now.Unix(),
			lastStatus:  runStatus,
			lastSummary: runSummary,
		}
		s.store.AppendLog(ctx, "archive", "info", fmt.Sprintf("定时计划「%s」执行完成：%s", sc.Name, runSummary))
		if len(items) > 0 && sc.Policy != "auto_safe_only" {
			s.notifyEvent(ctx, "archive", "Loom 定时扫描完成", fmt.Sprintf("计划「%s」：%s", sc.Name, runSummary))
		}
	}
	if len(updates) > 0 {
		s.schedulesMu.Lock()
		var latest []archive.ScheduleConfig
		_, _ = s.store.GetJSON(ctx, "schedules_config", &latest)
		merged := false
		for i := range latest {
			if u, ok := updates[latest[i].ID]; ok {
				latest[i].LastRunAt = u.lastRunAt
				latest[i].LastStatus = u.lastStatus
				latest[i].LastSummary = u.lastSummary
				merged = true
			}
		}
		if merged {
			_ = s.store.SetJSON(ctx, "schedules_config", latest)
		}
		s.schedulesMu.Unlock()
	}
}

func filterSafeScheduleItems(items []WorkbenchPlanItem, maxAuto int) []WorkbenchPlanItem {
	if maxAuto <= 0 {
		maxAuto = 50
	}
	out := make([]WorkbenchPlanItem, 0, min(len(items), maxAuto))
	seenDest := make(map[string]bool, len(items))
	for _, it := range items {
		if len(out) >= maxAuto {
			break
		}
		if it.Locked || it.ReviewRequired {
			continue
		}
		if it.ActionType == "trash" || it.ActionType == "delete" {
			continue
		}
		if it.BundleKind == archive.BundleArchive {
			continue
		}
		sub := strings.TrimSpace(it.TargetSubdir)
		if sub == "" {
			continue
		}
		name := strings.TrimSpace(it.ProposedName)
		if name == "" {
			name = it.OriginalName
		}
		destKey := strings.ToLower(sub + "::" + name)
		if seenDest[destKey] {
			continue
		}
		seenDest[destKey] = true
		it.Selected = true
		out = append(out, it)
	}
	return out
}

// matchCron5 evaluates standard 5-field cron expressions: minute hour dom month dow.
func matchCron5(expr string, t time.Time) bool {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return false
	}
	return matchCronField(fields[0], t.Minute(), 0, 59) &&
		matchCronField(fields[1], t.Hour(), 0, 23) &&
		matchCronField(fields[2], t.Day(), 1, 31) &&
		matchCronField(fields[3], int(t.Month()), 1, 12) &&
		matchCronField(fields[4], int(t.Weekday()), 0, 6)
}

func matchCronField(field string, val, minV, maxV int) bool {
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" || part == "*" {
			return true
		}
		step := 1
		if idx := strings.Index(part, "/"); idx >= 0 {
			s, err := strconv.Atoi(part[idx+1:])
			if err != nil || s <= 0 {
				continue
			}
			step = s
			part = part[:idx]
		}
		if part == "*" || part == "" {
			if (val-minV)%step == 0 {
				return true
			}
			continue
		}
		if idx := strings.Index(part, "-"); idx >= 0 {
			lo, err1 := strconv.Atoi(part[:idx])
			hi, err2 := strconv.Atoi(part[idx+1:])
			if err1 == nil && err2 == nil && val >= lo && val <= hi && (val-lo)%step == 0 {
				return true
			}
			continue
		}
		n, err := strconv.Atoi(part)
		if err == nil && n >= minV && n <= maxV && val == n {
			return true
		}
	}
	return false
}
