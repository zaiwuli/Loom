package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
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
)

var barkPathLineRe = regexp.MustCompile(`(?im)(?:路径|path)\s*[：:]\s*([^\r\n]+)`)
var barkLegacyCIDPrefixRe = regexp.MustCompile(`^(?:/\d+)+$`)

type BarkTriggerConfig struct {
	Enabled     bool   `json:"enabled"`
	DeviceKey   string `json:"device_key"`
	WindowSec   int    `json:"window_sec"`
	ScanCID     string `json:"scan_cid"`
	ScanName    string `json:"scan_name"`
	StripPrefix string `json:"strip_prefix"`
	BarkPrefix  string `json:"bark_prefix"`
	AutoExtract bool   `json:"auto_extract"`
	ForwardURL  string `json:"forward_url"`
}

type barkTarget struct {
	ReportedPath string
	RelativePath string
}

type barkWindowState struct {
	mu            sync.Mutex
	activeWinID   string
	activeCount   int
	activeTargets map[string]barkTarget
	timer         *time.Timer
	lastSignalAt  int64
	lastSummary   string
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
	cfg.StripPrefix = normalizeBarkPath(cfg.StripPrefix)
	cfg.BarkPrefix = normalizeBarkPath(cfg.BarkPrefix)
	cleared := false
	if barkLegacyCIDPrefixRe.MatchString(cfg.StripPrefix) {
		cfg.StripPrefix = ""
		cleared = true
	}
	if barkLegacyCIDPrefixRe.MatchString(cfg.BarkPrefix) {
		cfg.BarkPrefix = ""
		cleared = true
	}
	if cleared {
		_ = s.store.SetJSON(ctx, "bark_trigger_config", cfg)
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
	req.ScanCID = ""
	req.ScanName = ""
	req.StripPrefix = normalizeBarkPath(req.StripPrefix)
	if barkLegacyCIDPrefixRe.MatchString(req.StripPrefix) {
		req.StripPrefix = ""
	}
	req.BarkPrefix = normalizeBarkPath(req.BarkPrefix)
	if barkLegacyCIDPrefixRe.MatchString(req.BarkPrefix) {
		req.BarkPrefix = ""
	}
	if err := s.store.SetJSON(r.Context(), "bark_trigger_config", req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "bark", "info", fmt.Sprintf("已更新 Bark 联动触发配置（窗口 %d 秒，剥离前缀=%s，过滤前缀=%s，自动解压=%v）", req.WindowSec, req.StripPrefix, req.BarkPrefix, req.AutoExtract))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": req})
}

func (s *Server) handleTestBarkTrigger(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadBarkTriggerConfig(r.Context())
	if !cfg.Enabled {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先打开启用开关并点击右上角「保存」"})
		return
	}
	prefix := cfg.BarkPrefix
	if prefix == "" {
		prefix = "/离线下载"
	}
	testPath := prefix + "/测试压缩包.zip"
	if cfg.StripPrefix != "" && testPath != cfg.StripPrefix && !strings.HasPrefix(testPath, cfg.StripPrefix+"/") {
		testPath = cfg.StripPrefix + testPath
	}
	s.ingestBarkSignal(r.Context(), cfg, "Loom 模拟信号", "路径: "+testPath, "loom-test")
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
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" || subtle.ConstantTimeCompare([]byte(trimmedKey), []byte(cfg.DeviceKey)) != 1 {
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

func matchBarkPrefix(reportedPath, prefix string) (relPath string, matched bool) {
	rel, ok, _ := matchBarkPath(reportedPath, "", prefix)
	return rel, ok
}

// matchBarkPath strips an optional virtual mount prefix (e.g. "/115open" from OpenList/AList/CD2),
// then enforces an optional listen-filter prefix before returning the relative 115 path.
func matchBarkPath(reportedPath, stripPrefix, filterPrefix string) (relPath string, matched bool, stripped bool) {
	reportedPath = normalizeBarkPath(reportedPath)
	stripPrefix = normalizeBarkPath(stripPrefix)
	filterPrefix = normalizeBarkPath(filterPrefix)
	if reportedPath == "" {
		return "", false, false
	}

	effectivePath := reportedPath
	if stripPrefix != "" {
		if effectivePath == stripPrefix {
			return "", false, true
		}
		if strings.HasPrefix(effectivePath, stripPrefix+"/") {
			effectivePath = normalizeBarkPath(strings.TrimPrefix(effectivePath, stripPrefix))
			stripped = true
		}
	}

	if filterPrefix != "" {
		hitEffective := effectivePath == filterPrefix || strings.HasPrefix(effectivePath, filterPrefix+"/")
		hitReported := reportedPath == filterPrefix || strings.HasPrefix(reportedPath, filterPrefix+"/")
		if !hitEffective && !hitReported {
			return "", false, stripped
		}
	}

	rel := strings.Trim(effectivePath, "/")
	if rel == "" || len(strings.Split(rel, "/")) > 10 {
		return "", false, stripped
	}
	return rel, true, stripped
}

func (s *Server) ingestBarkSignal(ctx context.Context, cfg BarkTriggerConfig, title, body, group string) {
	reported := ""
	if m := barkPathLineRe.FindStringSubmatch(body); len(m) >= 2 {
		reported = normalizeBarkPath(m[1])
	} else if m := barkPathLineRe.FindStringSubmatch(title); len(m) >= 2 {
		reported = normalizeBarkPath(m[1])
	}

	effectiveStrip := normalizeBarkPath(cfg.StripPrefix)
	effectivePrefix := normalizeBarkPath(cfg.BarkPrefix)
	relPath, matched, stripped := matchBarkPath(reported, effectiveStrip, effectivePrefix)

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
		s.barkWin.activeTargets = map[string]barkTarget{}
		s.barkWin.timer = time.AfterFunc(winDur, func() {
			s.fireBarkWindow(winID)
		})
	} else {
		s.barkWin.activeCount++
	}
	if matched {
		if s.barkWin.activeTargets == nil {
			s.barkWin.activeTargets = map[string]barkTarget{}
		}
		const maxBarkWindowTargets = 15
		if _, exists := s.barkWin.activeTargets[relPath]; exists || len(s.barkWin.activeTargets) < maxBarkWindowTargets {
			s.barkWin.activeTargets[relPath] = barkTarget{
				ReportedPath: reported,
				RelativePath: relPath,
			}
		}
	}
	cnt := s.barkWin.activeCount
	s.barkWin.lastSignalAt = time.Now().Unix()
	s.barkWin.mu.Unlock()

	msg := fmt.Sprintf("收到 Bark 信号（当前窗口累计 %d 条，%d 秒后触发）", cnt, cfg.WindowSec)
	if matched {
		disp := "/" + relPath
		if stripped && effectiveStrip != "" {
			msg += fmt.Sprintf("：已剥离挂载前缀 %s → 定向路径 %s", effectiveStrip, disp)
		} else if effectivePrefix != "" {
			msg += fmt.Sprintf("：命中前缀 %s → 定向路径 %s", effectivePrefix, disp)
		} else {
			msg += fmt.Sprintf("：定向路径 %s", disp)
		}
	} else if reported != "" {
		msg += fmt.Sprintf("：路径 %s 未命中前缀 %s（已忽略防风控）", reported, effectivePrefix)
	} else {
		msg += "：通知未携带路径字段（已忽略防风控）"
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
	targets := make([]barkTarget, 0, len(s.barkWin.activeTargets))
	for _, t := range s.barkWin.activeTargets {
		targets = append(targets, t)
	}
	s.barkWin.activeWinID = ""
	s.barkWin.activeCount = 0
	s.barkWin.activeTargets = nil
	s.barkWin.timer = nil
	s.barkWin.mu.Unlock()

	parentCtx := s.bgCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, 2*time.Minute)
	defer cancel()

	// Anti-risk-control (aligned with Ark): NEVER fall back to full scan when no Bark path matched prefix.
	if len(targets) == 0 {
		summary := fmt.Sprintf("Bark 窗口到期（合并 %d 条信号）：未命中监听路径前缀，已跳过全盘扫描（防风控）", count)
		s.barkWin.mu.Lock()
		s.barkWin.lastSummary = summary
		s.barkWin.mu.Unlock()
		s.store.AppendLog(ctx, "bark", "info", summary)
		return
	}

	cfg := s.loadBarkTriggerConfig(ctx)
	totalScanned := 0
	submitted := 0
	failedTargets := 0
	const maxBarkWindowAutoExtract = 5
	for _, t := range targets {
		quota := 0
		if cfg.AutoExtract && submitted < maxBarkWindowAutoExtract {
			quota = maxBarkWindowAutoExtract - submitted
		}
		scanned, sub, err := s.scanBarkTarget(ctx, "0", t, quota)
		if err != nil {
			failedTargets++
			disp := "/"
			if t.RelativePath != "" {
				disp = "/" + t.RelativePath
			}
			s.store.AppendLog(ctx, "bark", "warn", fmt.Sprintf("Bark 定向路径 %s 解析失败：%v", disp, err))
			if p115.IsFatalRiskError(err) {
				break
			}
			continue
		}
		totalScanned += scanned
		submitted += sub
	}

	summary := fmt.Sprintf("Bark 窗口到期（合并 %d 条信号 / %d 组定向路径）：刷新 %d 项，自动提交云解压 %d 个压缩包", count, len(targets), totalScanned, submitted)
	if failedTargets > 0 {
		summary += fmt.Sprintf("（%d 组路径未找到）", failedTargets)
	}
	s.barkWin.mu.Lock()
	s.barkWin.lastSummary = summary
	s.barkWin.mu.Unlock()
	s.store.AppendLog(ctx, "bark", "info", summary)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "bark", Message: summary})
}

func (s *Server) listAllDirFiles(ctx context.Context, client *p115.Client, cid string) ([]p115.CloudFile, error) {
	var all []p115.CloudFile
	offset := 0
	for pageIdx := 0; pageIdx < 30; pageIdx++ {
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return nil, err
		}
		page, err := client.Files(ctx, cid, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Files...)
		if page.NextOffset == nil || *page.NextOffset <= offset {
			break
		}
		offset = *page.NextOffset
	}
	return all, nil
}

func matchUniqueDir(files []p115.CloudFile, name string) (p115.CloudFile, int) {
	var exactDirs, foldDirs []p115.CloudFile
	for _, f := range files {
		if !f.IsDir {
			continue
		}
		if f.Name == name {
			exactDirs = append(exactDirs, f)
		} else if strings.EqualFold(f.Name, name) {
			foldDirs = append(foldDirs, f)
		}
	}
	chosen := exactDirs
	if len(chosen) == 0 {
		chosen = foldDirs
	}
	if len(chosen) == 1 {
		return chosen[0], 1
	}
	return p115.CloudFile{}, len(chosen)
}

// scanBarkTarget walks only the exact relative path under scanCID (Ark-aligned).
// If the final segment is a primary archive file, it submits that file directly without extra directory sweeps.
func (s *Server) scanBarkTarget(ctx context.Context, scanCID string, target barkTarget, maxAutoExtract int) (scanned int, submitted int, err error) {
	autoExtract := maxAutoExtract > 0
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return 0, 0, fmt.Errorf("未连接 115")
	}

	curCID := scanCID
	rel := strings.Trim(target.RelativePath, "/")
	if rel != "" {
		parts := strings.Split(rel, "/")
		for idx := 0; idx < len(parts); idx++ {
			comp := strings.TrimSpace(parts[idx])
			if comp == "" {
				continue
			}
			files, listErr := s.listAllDirFiles(ctx, client, curCID)
			if listErr != nil {
				return 0, 0, listErr
			}
			if dirMatch, cnt := matchUniqueDir(files, comp); cnt == 1 {
				curCID = dirMatch.FID
				continue
			} else if cnt > 1 {
				return 0, 0, fmt.Errorf("存在多个同名子目录：%s", comp)
			}
			// Final path component is a file itself: handle directly without scanning parent folder.
			if idx == len(parts)-1 {
				for _, f := range files {
					if !f.IsDir && (f.Name == comp || strings.EqualFold(f.Name, comp)) {
						if extract.IsPrimaryArchiveName(f.Name) && f.Pickcode != "" {
							if autoExtract {
								siblings := make([]string, 0, len(files))
								for _, sf := range files {
									if !sf.IsDir {
										siblings = append(siblings, sf.Name)
									}
								}
								unpackCfg := s.loadUnpackConfig(ctx)
								isSplit, missWarn := checkCloudSplitVolume(f.Name, siblings)
								dec := extract.DecideRoute(extract.RouteInput{
									Filename:            f.Name,
									SizeBytes:           f.Size,
									IsSplitVolume:       isSplit,
									MissingVolumeReason: missWarn,
									PasswordCandidates:  len(unpackCfg.Passwords),
									HasDirectURL:        false,
								})
								if dec.Route != extract.RouteCloud115 {
									s.store.AppendLog(ctx, "bark", "info", fmt.Sprintf("Bark 跳过直指压缩包自动云解压（%s）：%s", f.Name, dec.Reason))
									return 1, 0, nil
								}
								it := WorkbenchPlanItem{
									FID:          f.FID,
									Pickcode:     f.Pickcode,
									SourceCID:    curCID,
									OriginalName: f.Name,
									BundleKind:   archive.BundleArchive,
									ExtractRoute: extract.RouteCloud115,
								}
								if exErr := s.submitCloudExtractAuto(ctx, it); exErr != nil {
									s.store.AppendLog(ctx, "bark", "warn", fmt.Sprintf("Bark 自动提交云解压失败（%s）：%v", f.Name, exErr))
									if p115.IsFatalRiskError(exErr) {
										return 1, 0, exErr
									}
								} else {
									return 1, 1, nil
								}
							}
							return 1, 0, nil
						}
						return 0, 0, nil
					}
				}
			}
			// Auto-tolerance for unconfigured virtual mount root prefixes (e.g. "/115open/最近接收/...")
			// using the already-fetched root listing (0 extra 115 API calls).
			if idx == 0 && curCID == "0" && idx+1 < len(parts) {
				nextComp := strings.TrimSpace(parts[idx+1])
				if nextComp != "" {
					if nextDir, cnt := matchUniqueDir(files, nextComp); cnt == 1 {
						s.store.AppendLog(ctx, "bark", "info", fmt.Sprintf("Bark 自动跳过未存在的虚拟挂载前缀 /%s → 命中 115 根目录 /%s", comp, nextDir.Name))
						curCID = nextDir.FID
						idx++
						continue
					}
				}
			}
			return 0, 0, fmt.Errorf("未找到子目录或文件：%s", comp)
		}
	}

	items, scanErr := s.scanWorkbenchItemsWithPriority(ctx, curCID, p115.P1ActiveTask)
	if scanErr != nil {
		return 0, 0, scanErr
	}
	scannedCount := len(items)
	if autoExtract {
		seenPickcodes := map[string]bool{}
		for _, it := range items {
			if it.BundleKind != archive.BundleArchive {
				continue
			}
			if it.Pickcode != "" {
				seenPickcodes[it.Pickcode] = true
			}
			if it.ExtractRoute == extract.RouteCloud115 && it.Pickcode != "" {
				if submitted >= maxAutoExtract {
					break
				}
				if exErr := s.submitCloudExtractAuto(ctx, it); exErr != nil {
					s.store.AppendLog(ctx, "bark", "warn", fmt.Sprintf("Bark 自动提交云解压失败（%s）：%v", it.OriginalName, exErr))
					if p115.IsFatalRiskError(exErr) {
						return scannedCount, submitted, exErr
					}
				} else {
					submitted++
				}
			} else {
				reason := strings.TrimSpace(it.Reason)
				if reason == "" {
					reason = string(it.ExtractRoute)
				}
				s.store.AppendLog(ctx, "bark", "info", fmt.Sprintf("Bark 跳过自动云解压（%s）：%s", it.OriginalName, reason))
			}
		}

		// Bounded sweep into non-date subfolders (depth <= 2, max 12 dirs) so archives nested inside
		// release folders under the Bark target directory are not missed.
		if submitted < maxAutoExtract {
			subScanned, subSubmitted := s.scanBarkNestedArchives(ctx, client, items, seenPickcodes, maxAutoExtract-submitted)
			scannedCount += subScanned
			submitted += subSubmitted
		}
	}
	return scannedCount, submitted, nil
}

func (s *Server) scanBarkNestedArchives(ctx context.Context, client *p115.Client, topItems []WorkbenchPlanItem, seenPickcodes map[string]bool, maxAutoExtract int) (scanned int, submitted int) {
	if maxAutoExtract <= 0 {
		return 0, 0
	}
	const (
		maxNestedDepth = 2
		maxNestedDirs  = 12
	)
	type dirNode struct {
		cid   string
		depth int
	}
	var queue []dirNode
	visited := map[string]bool{}
	for _, it := range topItems {
		if it.IsDir && it.FID != "" && !visited[it.FID] {
			visited[it.FID] = true
			queue = append(queue, dirNode{cid: it.FID, depth: 1})
		}
	}
	if len(queue) == 0 {
		return 0, 0
	}

	unpackCfg := s.loadUnpackConfig(ctx)
	dirsVisited := 0
	for len(queue) > 0 && dirsVisited < maxNestedDirs {
		if ctx.Err() != nil {
			break
		}
		cur := queue[0]
		queue = queue[1:]
		dirsVisited++

		files, err := s.listAllDirFiles(ctx, client, cur.cid)
		if err != nil {
			if p115.IsFatalRiskError(err) {
				break
			}
			continue
		}
		siblings := make([]string, 0, len(files))
		for _, f := range files {
			if !f.IsDir {
				siblings = append(siblings, f.Name)
			} else if cur.depth < maxNestedDepth && f.FID != "" && !visited[f.FID] {
				visited[f.FID] = true
				queue = append(queue, dirNode{cid: f.FID, depth: cur.depth + 1})
			}
		}
		for _, f := range files {
			if f.IsDir || !extract.IsPrimaryArchiveName(f.Name) || f.Pickcode == "" || seenPickcodes[f.Pickcode] {
				continue
			}
			seenPickcodes[f.Pickcode] = true
			scanned++
			isSplit, missWarn := checkCloudSplitVolume(f.Name, siblings)
			dec := extract.DecideRoute(extract.RouteInput{
				Filename:            f.Name,
				SizeBytes:           f.Size,
				IsSplitVolume:       isSplit,
				MissingVolumeReason: missWarn,
				PasswordCandidates:  len(unpackCfg.Passwords),
				HasDirectURL:        false,
			})
			if dec.Route == extract.RouteCloud115 {
				it := WorkbenchPlanItem{
					FID:          f.FID,
					Pickcode:     f.Pickcode,
					SourceCID:    cur.cid,
					OriginalName: f.Name,
					BundleKind:   archive.BundleArchive,
					ExtractRoute: extract.RouteCloud115,
				}
				if submitted >= maxAutoExtract {
					return scanned, submitted
				}
				if exErr := s.submitCloudExtractAuto(ctx, it); exErr != nil {
					s.store.AppendLog(ctx, "bark", "warn", fmt.Sprintf("Bark 自动提交子目录云解压失败（%s）：%v", f.Name, exErr))
					if p115.IsFatalRiskError(exErr) {
						return scanned, submitted
					}
				} else {
					submitted++
				}
			} else {
				s.store.AppendLog(ctx, "bark", "info", fmt.Sprintf("Bark 跳过子目录压缩包自动云解压（%s）：%s", f.Name, dec.Reason))
			}
		}
	}
	return scanned, submitted
}

func (s *Server) submitCloudExtractAuto(ctx context.Context, it WorkbenchPlanItem) error {
	_, err := s.startCloudExtract(ctx, cloudExtractParams{
		Pickcode:          it.Pickcode,
		FID:               it.FID,
		SourceCID:         it.SourceCID,
		FileName:          it.OriginalName,
		FallbackToSource:  true,
		TaskDetailDefault: "Bark 联动触发 115 云端解压，后台自动追踪进度",
		TaskDetailDateFmt: "Bark 联动解压至 %s 日期目录，后台自动追踪进度",
		EmitLogAndEvent:   false,
	})
	return err
}
