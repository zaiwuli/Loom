package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/plan"
	"github.com/zaiwuli/Loom/internal/storage"
)

const maxFolderPeeks = 30

type UnpackConfig struct {
	AutoExtractOffline  *bool    `json:"auto_extract_offline"`
	OutputDateDir       *bool    `json:"output_date_dir"`
	SquashRoot          *bool    `json:"squash_root"`
	OriginalAction      string   `json:"original_action"`      // archive | keep | delete
	ExtractOutputCID    string   `json:"extract_output_cid"`
	ExtractOutputName   string   `json:"extract_output_name,omitempty"`
	OriginalArchiveCID  string   `json:"original_archive_cid,omitempty"`
	KeepOriginalArchive *bool    `json:"keep_original_archive,omitempty"` // legacy read-only fallback
	SplitPhotoSet       bool     `json:"split_photo_set,omitempty"`
	Passwords           []string `json:"passwords"`
	PasswordsSealed     string   `json:"passwords_sealed,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

type WorkbenchPlanItem struct {
	FID          string             `json:"fid"`
	CID          string             `json:"cid"`
	SourceCID    string             `json:"source_cid"`
	IsDir        bool               `json:"is_dir"`
	OriginalPath string             `json:"original_path,omitempty"`
	OriginalName string             `json:"original_name"`
	ProposedName string             `json:"proposed_name"`
	Size           int64              `json:"size"`
	SHA1           string             `json:"sha1,omitempty"`
	Pickcode       string             `json:"pickcode,omitempty"`
	BundleKind     archive.BundleKind `json:"bundle_kind"`
	Atomic         bool               `json:"atomic"`
	ActionType     string             `json:"action_type,omitempty"` // move | trash | delete
	Category       string             `json:"category"`
	TargetSubdir   string             `json:"target_subdir"`
	Reason         string             `json:"reason"`
	ReviewRequired bool               `json:"review_required,omitempty"`
	Locked         bool               `json:"locked,omitempty"`
	DeferredFID    bool               `json:"deferred_fid,omitempty"`
	ExtractRoute   extract.RouteKind  `json:"extract_route,omitempty"`
	Selected       bool               `json:"selected"`
}

func (s *Server) loadUnpackConfig(ctx context.Context) UnpackConfig {
	cfg := UnpackConfig{
		AutoExtractOffline:  boolPtr(true),
		OutputDateDir:       boolPtr(true),
		SquashRoot:          boolPtr(true),
		Passwords:           []string{},
	}
	_, _ = s.store.GetJSON(ctx, "unpack_config", &cfg)
	if cfg.AutoExtractOffline == nil {
		cfg.AutoExtractOffline = boolPtr(true)
	}
	if cfg.OutputDateDir == nil {
		cfg.OutputDateDir = boolPtr(true)
	}
	if cfg.SquashRoot == nil {
		cfg.SquashRoot = boolPtr(true)
	}
	switch cfg.OriginalAction {
	case "archive", "keep", "delete":
	default:
		if cfg.KeepOriginalArchive != nil && !*cfg.KeepOriginalArchive {
			cfg.OriginalAction = "delete"
		} else {
			cfg.OriginalAction = "archive"
		}
	}
	cfg.KeepOriginalArchive = nil
	if cfg.PasswordsSealed != "" {
		if raw, err := s.store.OpenString(cfg.PasswordsSealed); err == nil {
			var list []string
			if json.Unmarshal([]byte(raw), &list) == nil {
				cfg.Passwords = list
			}
		}
	}
	cfg.PasswordsSealed = ""
	if cfg.Passwords == nil {
		cfg.Passwords = []string{}
	}
	return cfg
}

func (s *Server) saveUnpackConfig(ctx context.Context, req UnpackConfig) error {
	existing := s.loadUnpackConfig(ctx)
	pwdsIn := req.Passwords
	if pwdsIn == nil {
		pwdsIn = existing.Passwords
	}
	cleaned := make([]string, 0, len(pwdsIn))
	seen := make(map[string]bool, len(pwdsIn))
	for _, p := range pwdsIn {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			cleaned = append(cleaned, p)
		}
	}
	rawPwds, _ := json.Marshal(cleaned)
	sealedPwds, sealErr := s.store.SealString(string(rawPwds))
	if sealErr != nil {
		return sealErr
	}
	origArchCID := strings.TrimSpace(req.OriginalArchiveCID)
	if origArchCID == "" {
		origArchCID = existing.OriginalArchiveCID
	}
	if req.AutoExtractOffline == nil {
		req.AutoExtractOffline = existing.AutoExtractOffline
	}
	if req.AutoExtractOffline == nil {
		req.AutoExtractOffline = boolPtr(true)
	}
	if req.OutputDateDir == nil {
		req.OutputDateDir = boolPtr(true)
	}
	if req.SquashRoot == nil {
		req.SquashRoot = boolPtr(true)
	}
	switch req.OriginalAction {
	case "archive", "keep", "delete":
	default:
		req.OriginalAction = "archive"
	}

	persisted := UnpackConfig{
		AutoExtractOffline:  req.AutoExtractOffline,
		OutputDateDir:       req.OutputDateDir,
		SquashRoot:          req.SquashRoot,
		OriginalAction:      req.OriginalAction,
		ExtractOutputCID:    strings.TrimSpace(req.ExtractOutputCID),
		ExtractOutputName:   strings.TrimSpace(req.ExtractOutputName),
		OriginalArchiveCID:  origArchCID,
		SplitPhotoSet:       req.SplitPhotoSet,
		PasswordsSealed:     sealedPwds,
	}
	return s.store.SetJSON(ctx, "unpack_config", persisted)
}

func (s *Server) handleGetUnpack(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.loadUnpackConfig(r.Context()))
}

func (s *Server) handlePutUnpack(w http.ResponseWriter, r *http.Request) {
	var req UnpackConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if err := s.saveUnpackConfig(r.Context(), req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	saved := s.loadUnpackConfig(r.Context())
	s.store.AppendLog(r.Context(), "extract", "info", "已保存解压策略与密码本配置")
	s.bus.Publish(events.Event{Type: "unpack_updated", Topic: "extract", Message: "已保存解压策略与密码本配置"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unpack": saved})
}

func matchCategory(name, relPath, sha1 string, size int64, isDir bool, cfg archive.RuleConfig, junkSHA1 map[string]string) (string, string, string, bool) {
	return matchCategoryWithCIDs(name, relPath, sha1, size, isDir, cfg, junkSHA1, nil)
}

func matchCategoryWithCIDs(name, relPath, sha1 string, size int64, isDir bool, cfg archive.RuleConfig, junkSHA1 map[string]string, ancestorCIDs []string) (string, string, string, bool) {
	lower := strings.ToLower(name)
	ext := strings.ToLower(filepath.Ext(name))

	// 1. Confirmed junk -> action_type="trash" (direct 115 recycle bin with confirm_trash gate)
	if !isDir {
		if s := strings.ToLower(strings.TrimSpace(sha1)); s != "" && junkSHA1 != nil {
			if _, hit := junkSHA1[s]; hit {
				return archive.CatCleanup, archive.CatCleanup, "trash", false
			}
		}
		for _, ae := range cfg.AdExts {
			if ext != "" && strings.EqualFold(strings.TrimSpace(ae), ext) {
				return archive.CatCleanup, archive.CatCleanup, "trash", false
			}
		}
		maxAdBytes := int64(cfg.AdKeywordMaxMB * 1024 * 1024)
		if maxAdBytes > 0 && size > 0 && size <= maxAdBytes {
			for _, kw := range cfg.AdKeywords {
				kw = strings.TrimSpace(strings.ToLower(kw))
				if kw != "" && strings.Contains(lower, kw) {
					return archive.CatCleanup, archive.CatCleanup, "trash", false
				}
			}
		}
		if cfg.SmallVideoMB > 0 && size > 0 && size < int64(cfg.SmallVideoMB*1024*1024) {
			if cfg.EffectiveVideoExts()[ext] {
				return archive.CatCleanup, archive.CatCleanup + "/低质小视频", "trash", false
			}
		}
	}

	// 2. Old year quarantine -> action_type="delete" (move to 待删除/)
	if cfg.DeleteBeforeYear > 1990 {
		yr := cfg.MatchFolderYearOverrideWithCIDs(relPath, ancestorCIDs)
		if yr == 0 {
			yr = archive.ExtractDate(name).Year
		}
		if yr > 1990 && yr < cfg.DeleteBeforeYear {
			return archive.CatDelete, fmt.Sprintf("%s/%d年前旧资源", archive.CatDelete, cfg.DeleteBeforeYear), "delete", false
		}
	}

	// 3. Priority-sorted enabled categories (SubRules, Keywords, Extensions, Date-Tree YYYY年/YYYY-MM)
	cats := make([]archive.CategoryRule, 0, len(cfg.Categories))
	for _, c := range cfg.Categories {
		if c.Enabled {
			cats = append(cats, c)
		}
	}
	sort.SliceStable(cats, func(i, j int) bool { return cats[i].Priority < cats[j].Priority })

	var dateTreeCat *archive.CategoryRule
	for i := range cats {
		if cats[i].Mode == "date_tree" && dateTreeCat == nil {
			cCopy := cats[i]
			dateTreeCat = &cCopy
			break
		}
	}
	strongDateTreeHit := dateTreeCat != nil && matchesStrongDateTree(lower, dateTreeCat)

	for i := range cats {
		cat := cats[i]
		if cat.Mode == "fallback" || cat.Mode == "junk" || cat.Mode == "quarantine" || cat.Mode == "date_tree" {
			continue
		}
		baseTarget := strings.Trim(cat.TargetPath, "/")
		if baseTarget == "" {
			baseTarget = cat.Name
		}
		if len(cat.SubRules) > 0 && (cat.Mode == "keyword_sub" || (cat.Mode == "archive" && hasExtMatch(ext, cat.Extensions))) {
			for _, sr := range cat.SubRules {
				// Prevent generic leak/selfie catch-all sub-rules (e.g. keyword "流出") from hijacking
				// items explicitly tagged as hotel/camera captures (while preserving named author rules).
				if strongDateTreeHit && isGenericLeakSubRule(sr.Folder) {
					continue
				}
				for _, kw := range sr.Keywords {
					kw = strings.TrimSpace(strings.ToLower(kw))
					if kw != "" && strings.Contains(lower, kw) {
						sub := strings.Trim(sr.Folder, "/")
						if sub != "" {
							return cat.Name, baseTarget + "/" + sub, "move", false
						}
						return cat.Name, baseTarget, "move", false
					}
				}
			}
		}
		for _, kw := range cat.Keywords {
			kw = strings.TrimSpace(strings.ToLower(kw))
			if kw != "" && strings.Contains(lower, kw) {
				return cat.Name, baseTarget, "move", false
			}
		}
		if !isDir && hasExtMatch(ext, cat.Extensions) {
			return cat.Name, baseTarget, "move", false
		}
	}

	// 4. Date-Tree classification (YYYY年/YYYY-MM, explicit FolderYearOverrides only — never borrow outer download date shell)
	if dateTreeCat != nil {
		baseTarget := strings.Trim(dateTreeCat.TargetPath, "/")
		if baseTarget == "" {
			baseTarget = dateTreeCat.Name
		}
		dt := archive.ExtractDate(name)
		yr, mo := dt.Year, dt.Month
		if yr == 0 {
			yr = cfg.MatchFolderYearOverrideWithCIDs(relPath, ancestorCIDs)
		}
		if yr > 1990 && mo >= 1 && mo <= 12 {
			return dateTreeCat.Name, fmt.Sprintf("%s/%d年/%04d-%02d", baseTarget, yr, yr, mo), "move", false
		}
		if yr > 1990 {
			return dateTreeCat.Name, fmt.Sprintf("%s/%d年/未标注月份", baseTarget, yr), "move", false
		}
		if mo >= 1 && mo <= 12 {
			return dateTreeCat.Name, baseTarget + "/未标注日期/仅标注月日_无年份", "move", true
		}
		return dateTreeCat.Name, baseTarget + "/未标注日期/未标注年份_有文字描述", "move", true
	}

	return "默认归档", "", "move", false
}

func matchesStrongDateTree(lower string, cat *archive.CategoryRule) bool {
	if cat == nil {
		return false
	}
	for _, kw := range cat.Keywords {
		kw = strings.TrimSpace(strings.ToLower(kw))
		if kw != "" && strings.Contains(lower, kw) {
			return true
		}
	}
	if strings.Contains(cat.Name, "酒店") || strings.Contains(cat.Name, "偷拍") || strings.Contains(cat.TargetPath, "酒店") {
		for _, kw := range []string{"酒店偷拍", "酒店摄像头", "监控破解", "居家摄像头", "宾馆偷拍", "民宿偷拍", "开房偷拍"} {
			if strings.Contains(lower, kw) {
				return true
			}
		}
	}
	return false
}

func isGenericLeakSubRule(folder string) bool {
	f := strings.TrimSpace(folder)
	return f == "私拍泄密" || f == "其他自拍与人设"
}

func hasExtMatch(ext string, list []string) bool {
	if ext == "" {
		return false
	}
	for _, e := range list {
		if strings.EqualFold(strings.TrimSpace(e), ext) {
			return true
		}
	}
	return false
}

type workbenchScanResult struct {
	Items          []WorkbenchPlanItem
	Truncated      bool
	TruncateReason string
	ExpandedDirs   int
}

const defaultWorkbenchScanBudget = 45 * time.Second

func (s *Server) scanWorkbenchItems(ctx context.Context, rawCID string) ([]WorkbenchPlanItem, error) {
	return s.scanWorkbenchItemsWithPriority(ctx, rawCID, p115.P0Interactive)
}

func (s *Server) scanWorkbenchItemsWithPriority(ctx context.Context, rawCID string, prio p115.Priority) ([]WorkbenchPlanItem, error) {
	res, err := s.scanWorkbenchWithBudget(ctx, rawCID, prio, defaultWorkbenchScanBudget)
	return res.Items, err
}

func (s *Server) scanWorkbenchWithBudget(ctx context.Context, rawCID string, prio p115.Priority, timeBudget time.Duration) (workbenchScanResult, error) {
	s.mu.RLock()
	client := s.client
	rootCID := s.p115.CloudRootCID
	s.mu.RUnlock()
	if client == nil {
		return workbenchScanResult{}, fmt.Errorf("请先配置 115 Cookie")
	}

	scanCID := strings.TrimSpace(rawCID)
	if scanCID == "" {
		scanCID = strings.TrimSpace(rootCID)
	}
	if scanCID == "" {
		scanCID = "0"
	}

	rulesCfg, err := s.store.LoadRules(ctx)
	if err != nil {
		return workbenchScanResult{}, err
	}
	unpackCfg := s.loadUnpackConfig(ctx)
	junkSHA1 := map[string]string{}
	_, _ = s.store.GetJSON(ctx, "junk_sha1_blacklist", &junkSHA1)
	lockedCIDs := map[string]bool{}
	if activeTasks, aerr := s.store.ListActiveOfflineTasks(ctx); aerr == nil {
		for _, at := range activeTasks {
			if tc := strings.TrimSpace(at.TargetCID); tc != "" {
				lockedCIDs[tc] = true
			}
		}
	}

	dirListCache := make(map[string][]p115.CloudFile, 32)
	listDir := func(dirCID string) ([]p115.CloudFile, error) {
		if cached, ok := dirListCache[dirCID]; ok {
			return cached, nil
		}
		var out []p115.CloudFile
		offset := 0
		for pageNum := 0; pageNum < 5; pageNum++ {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if err := s.gateway.Acquire(ctx, prio); err != nil {
				return out, err
			}
			page, err := client.Files(ctx, dirCID, offset)
			if err != nil {
				return out, err
			}
			out = append(out, page.Files...)
			if page.NextOffset == nil || *page.NextOffset <= offset {
				break
			}
			offset = *page.NextOffset
		}
		dirListCache[dirCID] = out
		return out, nil
	}

	s.mu.RLock()
	offlineCID := strings.TrimSpace(s.p115.OfflineCID)
	scanDepthCfg := s.p115.ScanDepth
	s.mu.RUnlock()
	maxDepth := scanDepthCfg
	if maxDepth < 2 {
		maxDepth = 4
	}
	if maxDepth > 6 {
		maxDepth = 6
	}

	outputRootCID := strings.TrimSpace(rulesCfg.DefaultOutputRootCID)
	sysDrillCIDs := map[string]bool{}
	for _, c := range []string{
		strings.TrimSpace(unpackCfg.ExtractOutputCID),
		offlineCID,
		strings.TrimSpace(unpackCfg.OriginalArchiveCID),
	} {
		if c != "" && c != "0" {
			sysDrillCIDs[c] = true
		}
	}
	sysDrillNames := map[string]bool{
		"解压输出": true,
		"离线下载": true,
		"原压缩包归档": true,
	}
	archiveRootNames := map[string]bool{
		"归档区": true,
	}
	dirNodes := map[string]SnapshotDirNode{}
	recordDir := func(cid, parentCID, name string, depth int) {
		cid = strings.TrimSpace(cid)
		parentCID = strings.TrimSpace(parentCID)
		trimmed := strings.TrimSpace(name)
		if cid == "" || cid == "0" || cid == scanCID {
			return
		}
		protected := cid == outputRootCID || cid == strings.TrimSpace(rootCID) || sysDrillCIDs[cid] || lockedCIDs[cid] || isProtectedSystemDirName(trimmed)
		dirNodes[cid] = SnapshotDirNode{
			CID:       cid,
			ParentCID: parentCID,
			Name:      trimmed,
			Depth:     depth,
			Protected: protected,
		}
	}

	// Smart recursive expansion:
	// - Never emit system work-dir shells (归档区 / 解压输出 / 离线下载) as movable media items.
	// - Auto-penetrate date shells (YYYY-MM-DD) and multi-level category/container folders until reaching leaf files or media bundles.
	type scannedEntry struct {
		file       p115.CloudFile
		parentCID  string
		relPrefix  string
		subEntries []archive.BundleEntry
		emptyDir   bool
	}
	type dirTask struct {
		cid       string
		relPrefix string
		depth     int
	}
	todayStr := time.Now().Format("2006-01-02")
	isProtectedEmptyDir := func(cid, name string) bool {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || trimmed == todayStr {
			return true
		}
		if sysDrillCIDs[cid] || sysDrillNames[trimmed] || archiveRootNames[trimmed] || (outputRootCID != "" && cid == outputRootCID) {
			return true
		}
		return false
	}

	isOpticalDiscSub := func(files []p115.CloudFile) bool {
		for _, sf := range files {
			if !sf.IsDir {
				continue
			}
			up := strings.ToUpper(strings.TrimSpace(sf.Name))
			if up == "BDMV" || up == "VIDEO_TS" || up == "CERTIFICATE" {
				return true
			}
		}
		return false
	}
	isOpticalDiscName := func(name string) bool {
		up := strings.ToUpper(strings.TrimSpace(name))
		return up == "BDMV" || up == "VIDEO_TS" || up == "CERTIFICATE"
	}
	isContainerFolder := func(dirName string, files []p115.CloudFile) bool {
		if isOpticalDiscName(dirName) || len(files) == 0 || isOpticalDiscSub(files) {
			return false
		}
		dirCnt, fileCnt := 0, 0
		for _, sf := range files {
			if sf.IsDir {
				dirCnt++
			} else {
				fileCnt++
			}
		}
		if dirCnt > 0 && fileCnt == 0 {
			return true
		}
		return dirCnt >= 2 && fileCnt <= 2
	}

	const maxExpandedDirs = 80
	const maxScannedItems = 1500
	scanStart := time.Now()
	budgetExceeded := func() bool {
		return timeBudget > 0 && time.Since(scanStart) >= timeBudget
	}
	hardBudgetExceeded := func() bool {
		return timeBudget > 0 && time.Since(scanStart) >= timeBudget*2
	}
	truncated := false
	truncReason := ""
	expandedDirs := 0
	entries := make([]scannedEntry, 0, 64)
	queue := []dirTask{{cid: scanCID, relPrefix: "", depth: 0}}

	for len(queue) > 0 && len(entries) < maxScannedItems {
		if ctx.Err() != nil {
			break
		}
		if (len(entries) > 0 && budgetExceeded()) || hardBudgetExceeded() {
			truncated = true
			truncReason = fmt.Sprintf("该目录较大，本次已安全扫描前 %d 个子目录（共 %d 项）；整理完当前批次后再点扫描即可继续下一批，避免超时与触发 115 风控", expandedDirs, len(entries))
			break
		}
		cur := queue[0]
		queue = queue[1:]

		files, err := listDir(cur.cid)
		if err != nil {
			if cur.depth == 0 {
				return workbenchScanResult{}, err
			}
			continue
		}
		if cur.depth > 0 && len(files) == 0 {
			if node, ok := dirNodes[cur.cid]; ok && !node.Protected && !isProtectedEmptyDir(cur.cid, node.Name) {
				parentRel := ""
				if idx := strings.LastIndex(cur.relPrefix, "/"); idx >= 0 {
					parentRel = cur.relPrefix[:idx]
				}
				entries = append(entries, scannedEntry{
					file: p115.CloudFile{
						FID:   cur.cid,
						CID:   node.ParentCID,
						Name:  node.Name,
						IsDir: true,
					},
					parentCID: node.ParentCID,
					relPrefix: parentRel,
					emptyDir:  true,
				})
			}
			continue
		}

		for _, f := range files {
			if len(entries) >= maxScannedItems || ctx.Err() != nil {
				if len(entries) >= maxScannedItems {
					truncated = true
					truncReason = fmt.Sprintf("目录条目较多，已按单次 %d 项安全上限截断预览；整理完当前批次后再点扫描即可继续", maxScannedItems)
				}
				break
			}
			if !f.IsDir {
				entries = append(entries, scannedEntry{
					file:      f,
					parentCID: cur.cid,
					relPrefix: cur.relPrefix,
				})
				continue
			}

			nextPrefix := f.Name
			if cur.relPrefix != "" {
				nextPrefix = cur.relPrefix + "/" + f.Name
			}
			trimmedName := strings.TrimSpace(f.Name)

			// Skip archive output root when scanning an ancestor folder to prevent self-nesting;
			// if the user explicitly scans inside the archive root itself, its children are processed normally.
			if (outputRootCID != "" && f.FID == outputRootCID) || (cur.depth == 0 && archiveRootNames[trimmedName]) {
				continue
			}

			isForceDrill := reStrictDateDir.MatchString(trimmedName) || sysDrillCIDs[f.FID] || (cur.depth == 0 && sysDrillNames[trimmedName])
			if isForceDrill {
				if f.FID != "" && cur.depth+1 <= maxDepth {
					if expandedDirs >= maxExpandedDirs || budgetExceeded() {
						truncated = true
						continue
					}
					expandedDirs++
					recordDir(f.FID, cur.cid, f.Name, cur.depth+1)
					queue = append(queue, dirTask{cid: f.FID, relPrefix: nextPrefix, depth: cur.depth + 1})
				}
				continue
			}

			// Peek folder children once to decide: penetrate container/category folders OR keep as leaf media bundle.
			var subEntries []archive.BundleEntry
			isEmptyDir := false
			if f.FID != "" && cur.depth+1 <= maxDepth {
				if expandedDirs >= maxExpandedDirs || (len(entries) > 0 && budgetExceeded()) {
					truncated = true
					break
				}
				expandedDirs++
				if subFiles, serr := listDir(f.FID); serr == nil {
					if len(subFiles) == 0 && !isProtectedEmptyDir(f.FID, f.Name) {
						isEmptyDir = true
					}
					if isContainerFolder(f.Name, subFiles) {
						recordDir(f.FID, cur.cid, f.Name, cur.depth+1)
						for _, sf := range subFiles {
							if len(entries) >= maxScannedItems {
								truncated = true
								break
							}
							if !sf.IsDir {
								entries = append(entries, scannedEntry{
									file:      sf,
									parentCID: f.FID,
									relPrefix: nextPrefix,
								})
							} else if sf.FID != "" {
								sfTrimmed := strings.TrimSpace(sf.Name)
								if (outputRootCID != "" && sf.FID == outputRootCID) || archiveRootNames[sfTrimmed] {
									continue
								}
								subPfx := nextPrefix + "/" + sf.Name
								sfDrill := reStrictDateDir.MatchString(sfTrimmed) || sysDrillCIDs[sf.FID]
								if sfDrill && cur.depth+2 <= maxDepth {
									if expandedDirs >= maxExpandedDirs || budgetExceeded() {
										truncated = true
										continue
									}
									expandedDirs++
									recordDir(sf.FID, f.FID, sf.Name, cur.depth+2)
									queue = append(queue, dirTask{cid: sf.FID, relPrefix: subPfx, depth: cur.depth + 2})
									continue
								}
								var sfSubEntries []archive.BundleEntry
								sfEmpty := false
								if cur.depth+2 <= maxDepth && expandedDirs < maxExpandedDirs && !budgetExceeded() {
									expandedDirs++
									if sfFiles, sfErr := listDir(sf.FID); sfErr == nil {
										if len(sfFiles) == 0 && !isProtectedEmptyDir(sf.FID, sf.Name) {
											sfEmpty = true
										}
										if isContainerFolder(sf.Name, sfFiles) {
											recordDir(sf.FID, f.FID, sf.Name, cur.depth+2)
											queue = append(queue, dirTask{cid: sf.FID, relPrefix: subPfx, depth: cur.depth + 2})
											continue
										}
										for _, ssf := range sfFiles {
											sfSubEntries = append(sfSubEntries, archive.BundleEntry{
												RelPath: ssf.Name,
												Size:    ssf.Size,
												IsDir:   ssf.IsDir,
											})
										}
									}
								} else if cur.depth+2 <= maxDepth {
									truncated = true
								}
								entries = append(entries, scannedEntry{
									file:       sf,
									parentCID:  f.FID,
									relPrefix:  nextPrefix,
									subEntries: sfSubEntries,
									emptyDir:   sfEmpty,
								})
							}
						}
						continue
					}
					for _, sf := range subFiles {
						subEntries = append(subEntries, archive.BundleEntry{
							RelPath: sf.Name,
							Size:    sf.Size,
							IsDir:   sf.IsDir,
						})
					}
				}
			}

			entries = append(entries, scannedEntry{
				file:       f,
				parentCID:  cur.cid,
				relPrefix:  cur.relPrefix,
				subEntries: subEntries,
				emptyDir:   isEmptyDir,
			})
		}
	}
	if truncated && truncReason == "" {
		truncReason = fmt.Sprintf("该目录较大，本次已安全扫描前 %d 个子目录（共 %d 项）；整理完当前批次后再点扫描即可继续下一批，避免超时与触发 115 风控", expandedDirs, len(entries))
	}

	siblingsByParent := map[string][]string{}
	for _, ent := range entries {
		if !ent.file.IsDir {
			siblingsByParent[ent.parentCID] = append(siblingsByParent[ent.parentCID], ent.file.Name)
		}
	}

	rawEntries := make([]SnapshotRawEntry, 0, len(entries))
	for _, ent := range entries {
		f := ent.file
		origPath := f.Name
		if ent.relPrefix != "" {
			origPath = ent.relPrefix + "/" + f.Name
		}
		rec := SnapshotRawEntry{
			FID:        f.FID,
			ParentCID:  ent.parentCID,
			IsDir:      f.IsDir,
			Name:       f.Name,
			OrigPath:   origPath,
			Size:       f.Size,
			SHA1:       f.SHA1,
			Pickcode:   f.Pickcode,
			SubEntries: ent.subEntries,
			EmptyDir:   ent.emptyDir,
		}
		if !f.IsDir && extract.IsArchiveExt(f.Name) {
			rec.SiblingNames = siblingsByParent[ent.parentCID]
		}
		rawEntries = append(rawEntries, rec)
	}

	_ = rulesCfg
	_ = unpackCfg
	_ = junkSHA1
	_ = lockedCIDs
	snap := WorkbenchSnapshot{
		SourceCID: scanCID,
		CreatedAt: time.Now().Unix(),
		Entries:   rawEntries,
		DirNodes:  dirNodes,
	}
	_ = s.store.SetJSON(ctx, "workbench_last_snapshot", snap)
	items, cerr := s.computeItemsFromSnapshot(ctx, snap)
	if cerr != nil {
		return workbenchScanResult{}, cerr
	}
	return workbenchScanResult{
		Items:          items,
		Truncated:      truncated,
		TruncateReason: truncReason,
		ExpandedDirs:   expandedDirs,
	}, nil
}

func (s *Server) handleWorkbenchScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CID string `json:"cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	scanRes, err := s.scanWorkbenchWithBudget(r.Context(), req.CID, p115.P0Interactive, defaultWorkbenchScanBudget)
	if err != nil {
		code := http.StatusBadGateway
		if strings.Contains(err.Error(), "Cookie") {
			code = http.StatusPreconditionFailed
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	scanCID := strings.TrimSpace(req.CID)
	if scanCID == "" {
		s.mu.RLock()
		scanCID = strings.TrimSpace(s.p115.CloudRootCID)
		s.mu.RUnlock()
	}
	if scanCID == "" {
		scanCID = "0"
	}
	logMsg := fmt.Sprintf("扫描目录 CID %s 完成，共 %d 项待预览", scanCID, len(scanRes.Items))
	if scanRes.Truncated {
		logMsg += fmt.Sprintf("（大目录已按安全预算分批扫描前 %d 个子目录）", scanRes.ExpandedDirs)
	}
	s.store.AppendLog(r.Context(), "workbench", "info", logMsg)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"source_cid":      scanCID,
		"items":           scanRes.Items,
		"truncated":       scanRes.Truncated,
		"truncate_reason": scanRes.TruncateReason,
	})
}

func callWithBusyRetry(ctx context.Context, fn func() error) error {
	backoffs := []time.Duration{3 * time.Second, 6 * time.Second, 12 * time.Second}
	var err error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		err = fn()
		if err == nil {
			return nil
		}
		if !strings.Contains(err.Error(), "REMOTE_BUSY") && !strings.Contains(err.Error(), "990009") {
			return err
		}
		if attempt == len(backoffs) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoffs[attempt]):
		}
	}
	return err
}

type workbenchExecuteRequest struct {
	RunID        string              `json:"run_id,omitempty"`
	SourceCID    string              `json:"source_cid"`
	OutputCID    string              `json:"output_cid"`
	Canary       bool                `json:"canary"`
	CanaryLimit  int                 `json:"canary_limit"`
	ConfirmTrash bool                `json:"confirm_trash"`
	Items        []WorkbenchPlanItem `json:"items"`
}

func (s *Server) handleWorkbenchExecute(w http.ResponseWriter, r *http.Request) {
	var req workbenchExecuteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	res, statusCode, err := s.executeWorkbenchPlan(r.Context(), req)
	if err != nil {
		writeJSON(w, statusCode, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, statusCode, res)
}

func (s *Server) executeWorkbenchPlan(ctx context.Context, req workbenchExecuteRequest) (map[string]any, int, error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return nil, http.StatusPreconditionFailed, fmt.Errorf("请先配置 115 Cookie")
	}
	if !s.workbenchExecMu.TryLock() {
		return nil, http.StatusConflict, fmt.Errorf("当前已有归档任务在执行中，请等待完成后再提交")
	}
	defer s.workbenchExecMu.Unlock()

	rulesCfg, _ := s.store.LoadRules(ctx)
	outputRoot := strings.TrimSpace(req.OutputCID)
	if outputRoot == "" {
		outputRoot = strings.TrimSpace(rulesCfg.DefaultOutputRootCID)
	}

	// Backend fallback: if any selected item arrives with deferred/empty FID, resolve via batch index cache first.
	var missingPaths []string
	for _, it := range req.Items {
		if it.Selected && strings.TrimSpace(it.FID) == "" && strings.TrimSpace(it.OriginalPath) != "" {
			missingPaths = append(missingPaths, it.OriginalPath)
		}
	}
	if len(missingPaths) > 0 {
		resolveRes, rerr := s.resolvePlanItemsBatch(ctx, req.SourceCID, missingPaths, missingPaths, false)
		if rerr != nil {
			return nil, http.StatusBadGateway, fmt.Errorf("自动批量同步 115 文件 ID 失败：%w", rerr)
		}
		for i := range req.Items {
			if req.Items[i].Selected && strings.TrimSpace(req.Items[i].FID) == "" {
				norm := normalizePlanLookupPath(req.Items[i].OriginalPath)
				if hit, ok := resolveRes.Resolved[norm]; ok && hit.FID != "" {
					req.Items[i].FID = hit.FID
					req.Items[i].CID = hit.FID
					if hit.ParentCID != "" {
						req.Items[i].SourceCID = hit.ParentCID
					}
					if hit.Size > 0 {
						req.Items[i].Size = hit.Size
					}
					req.Items[i].DeferredFID = false
				}
			}
		}
	}

	selected := make([]WorkbenchPlanItem, 0, len(req.Items))
	destSeen := make(map[string]string, len(req.Items))
	for _, it := range req.Items {
		if !it.Selected || strings.TrimSpace(it.FID) == "" {
			continue
		}
		cleanSub, err := plan.SanitizeRelPath(it.TargetSubdir)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		it.TargetSubdir = cleanSub
		name := strings.TrimSpace(it.ProposedName)
		if name == "" {
			name = strings.TrimSpace(it.OriginalName)
		}
		name = archive.SafeTruncateFilename(name, archive.DefaultMaxFilenameBytes)
		if err := plan.ValidateBasename(name); err != nil {
			return nil, http.StatusBadRequest, err
		}
		it.ProposedName = name
		// Enforce collision check only on moved/renamed items (trash goes straight to 115 recycle bin).
		if it.ActionType != "trash" {
			baseDest := outputRoot
			if baseDest == "" {
				baseDest = strings.TrimSpace(req.SourceCID)
			}
			if baseDest == "" {
				baseDest = strings.TrimSpace(it.SourceCID)
			}
			destKey := strings.ToLower(baseDest + "/" + cleanSub + "::" + name)
			if prev, dup := destSeen[destKey]; dup {
				return nil, http.StatusBadRequest, fmt.Errorf("目标目录存在重名冲突（%s 与 %s），请先在双栏预览改名或跳过其中一项", prev, it.OriginalName)
			}
			destSeen[destKey] = it.OriginalName
		}
		selected = append(selected, it)
	}
	if len(selected) == 0 {
		return map[string]any{"ok": true, "succeeded": 0, "failed": 0}, http.StatusOK, nil
	}

	// Sort deepest-first before Canary slicing so nested child folders always execute before parents.
	sort.SliceStable(selected, func(i, j int) bool {
		return strings.Count(selected[i].OriginalPath, "/") > strings.Count(selected[j].OriginalPath, "/")
	})

	const batchLimit = 50
	canaryLimit := req.CanaryLimit
	if canaryLimit <= 0 || canaryLimit > batchLimit {
		canaryLimit = batchLimit
	}
	canaryPaused := false
	remainingCount := 0
	toRun := selected
	if req.Canary && len(selected) > canaryLimit {
		toRun = selected[:canaryLimit]
		canaryPaused = true
		remainingCount = len(selected) - canaryLimit
	}

	succeeded := 0
	failed := 0
	wave := newWriteWaveLimiter()
	var errs []string
	var doneIDs []string
	var failedIDs []string
	movedCIDUpdates := make(map[string]string)
	var rollbackItems []plan.PlanItem
	folderCache := make(map[string]string)

	sampleNames := func(chunk []WorkbenchPlanItem) string {
		names := make([]string, 0, 3)
		for i := 0; i < len(chunk) && i < 3; i++ {
			names = append(names, chunk[i].OriginalName)
		}
		if len(chunk) > 3 {
			return strings.Join(names, "、") + " 等"
		}
		return strings.Join(names, "、")
	}
	appendRollback := func(it WorkbenchPlanItem, newParentCID string) {
		origRelDir := ""
		if op := strings.Trim(strings.ReplaceAll(strings.TrimSpace(it.OriginalPath), "\\", "/"), "/"); op != "" {
			d := path.Dir(op)
			if d != "." && d != "/" {
				origRelDir = d
			}
		}
		curPath := it.ProposedName
		if it.TargetSubdir != "" {
			curPath = it.TargetSubdir + "/" + it.ProposedName
		}
		rollbackItems = append(rollbackItems, plan.PlanItem{
			FID:          it.FID,
			ParentCID:    newParentCID,
			IsDir:        it.IsDir,
			OriginalPath: curPath,
			TargetDir:    origRelDir,
			TargetName:   it.OriginalName,
			Action:       "move",
			Reason:       "回滚自上次归档操作",
		})
	}

	// Phase 0: Direct 115 Recycle Bin Trash (with confirm_trash gate + automatic SHA1 blacklist writeback)
	trashBySrc := make(map[string][]WorkbenchPlanItem)
	nonTrash := make([]WorkbenchPlanItem, 0, len(toRun))
	for _, it := range toRun {
		if it.Locked {
			continue
		}
		if it.ActionType == "trash" {
			src := strings.TrimSpace(it.SourceCID)
			if src == "" {
				src = strings.TrimSpace(req.SourceCID)
			}
			trashBySrc[src] = append(trashBySrc[src], it)
		} else {
			nonTrash = append(nonTrash, it)
		}
	}
	if len(trashBySrc) > 0 && !req.ConfirmTrash {
		return nil, http.StatusUnprocessableEntity, fmt.Errorf("包含直删 115 回收站的垃圾文件，请先勾选二次确认后再执行")
	}
	riskHalted := false
	if len(trashBySrc) > 0 {
		junkSHA1 := map[string]string{}
		_, _ = s.store.GetJSON(ctx, "junk_sha1_blacklist", &junkSHA1)
		shaChanged := false
	trashLoop:
		for src, list := range trashBySrc {
			for start := 0; start < len(list); start += batchLimit {
				end := start + batchLimit
				if end > len(list) {
					end = len(list)
				}
				chunk := list[start:end]
				fids := make([]string, 0, len(chunk))
				for _, it := range chunk {
					if strings.TrimSpace(it.FID) != "" {
						fids = append(fids, it.FID)
					}
				}
				if len(fids) == 0 {
					continue
				}
				if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
					failed += len(fids)
					failedIDs = append(failedIDs, fids...)
					errs = append(errs, "直删垃圾被限流："+err.Error())
					if p115.IsFatalRiskError(err) {
						riskHalted = true
						break trashLoop
					}
					continue
				}
				if err := client.BatchDelete(ctx, src, fids); err != nil {
					failed += len(fids)
					failedIDs = append(failedIDs, fids...)
					errs = append(errs, fmt.Sprintf("直删 %d 个垃圾文件失败：%v", len(fids), err))
					if p115.IsFatalRiskError(err) {
						riskHalted = true
						break trashLoop
					}
					continue
				}
				succeeded += len(fids)
				doneIDs = append(doneIDs, fids...)
				for _, it := range chunk {
					if s := strings.ToLower(strings.TrimSpace(it.SHA1)); s != "" {
						if _, ok := junkSHA1[s]; !ok {
							junkSHA1[s] = it.OriginalName
							shaChanged = true
						}
					}
				}
			}
		}
		if shaChanged {
			_ = s.store.SetJSON(ctx, "junk_sha1_blacklist", junkSHA1)
		}
	}

	// Sort non-trash items deepest-first so nested child folders move before parents.
	sort.SliceStable(nonTrash, func(i, j int) bool {
		di := strings.Count(nonTrash[i].OriginalPath, "/")
		dj := strings.Count(nonTrash[j].OriginalPath, "/")
		return di > dj
	})

	// Track touched old YYYY-MM-DD source folders for Phase 4 safe empty-shell cleanup.
	touchedDateShells := map[string]string{} // dateCID -> YYYY-MM-DD
	todayStr := time.Now().Format("2006-01-02")

	// Step 1: Resolve destination folder CIDs (supporting TargetSubdir even when outputRoot is empty) & group moves.
	type moveGroupKey struct{ srcCID, destCID string }
	moveGroups := make(map[moveGroupKey][]WorkbenchPlanItem)
	var moveOrder []moveGroupKey
	renameOnly := make([]WorkbenchPlanItem, 0)

	for _, it := range nonTrash {
		if riskHalted {
			break
		}
		if idx := strings.Index(it.OriginalPath, "/"); idx > 0 {
			prefix := it.OriginalPath[:idx]
			if reStrictDateDir.MatchString(prefix) && prefix < todayStr && strings.TrimSpace(it.SourceCID) != "" {
				touchedDateShells[strings.TrimSpace(it.SourceCID)] = prefix
			}
		}
		if ctx.Err() != nil {
			break
		}
		itemID := strings.TrimSpace(it.FID)
		if itemID == "" {
			failed++
			errs = append(errs, it.OriginalName+": 缺少文件/目录 ID")
			continue
		}
		srcCID := strings.TrimSpace(it.SourceCID)
		if srcCID == "" {
			srcCID = strings.TrimSpace(req.SourceCID)
		}
		baseCID := outputRoot
		if baseCID == "" {
			baseCID = strings.TrimSpace(req.SourceCID)
		}
		if baseCID == "" {
			baseCID = srcCID
		}
		destCID := baseCID
		if sub := strings.Trim(it.TargetSubdir, "/"); sub != "" && destCID != "" {
			for _, seg := range strings.Split(sub, "/") {
				seg = strings.TrimSpace(seg)
				if seg == "" {
					continue
				}
				ck := destCID + "/" + seg
				if cached, ok := folderCache[ck]; ok {
					destCID = cached
					continue
				}
				var nextCID string
				err := callWithBusyRetry(ctx, func() error {
					if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
						return err
					}
					var e error
					nextCID, e = client.EnsureFolder(ctx, destCID, seg)
					return e
				})
				if err != nil {
					errs = append(errs, it.OriginalName+" 创建目录失败: "+err.Error())
					destCID = ""
					if p115.IsFatalRiskError(err) {
						riskHalted = true
					}
					break
				}
				folderCache[ck] = nextCID
				destCID = nextCID
			}
		}
		if destCID == "" {
			failed++
			failedIDs = append(failedIDs, itemID)
			continue
		}
		if destCID == itemID {
			failed++
			failedIDs = append(failedIDs, itemID)
			errs = append(errs, it.OriginalName+": 目标目录不能是文件夹自身")
			continue
		}
		if destCID != srcCID {
			k := moveGroupKey{srcCID: srcCID, destCID: destCID}
			if _, exists := moveGroups[k]; !exists {
				moveOrder = append(moveOrder, k)
			}
			moveGroups[k] = append(moveGroups[k], it)
		} else {
			renameOnly = append(renameOnly, it)
		}
	}

	// Step 2: Execute grouped BatchMove (<= 50/batch, 1.5s pacing; client already retries 990009), then BatchRename.
	batchIdx := 0
moveLoop:
	for _, key := range moveOrder {
		group := moveGroups[key]
		for start := 0; start < len(group); start += batchLimit {
			end := start + batchLimit
			if end > len(group) {
				end = len(group)
			}
			chunk := group[start:end]
			if batchIdx > 0 {
				select {
				case <-ctx.Done():
					errs = append(errs, "执行已取消")
					break moveLoop
				case <-time.After(1500 * time.Millisecond):
				}
			}
			batchIdx++
			fids := make([]string, 0, len(chunk))
			renames := make(map[string]string)
			for _, it := range chunk {
				fids = append(fids, it.FID)
				if it.ProposedName != "" && it.ProposedName != it.OriginalName {
					renames[it.FID] = it.ProposedName
				}
			}
			if riskHalted {
				break moveLoop
			}
			if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				failed += len(chunk)
				failedIDs = append(failedIDs, fids...)
				errs = append(errs, fmt.Sprintf("批量移动 %d 项（%s）被限流暂停：%v", len(chunk), sampleNames(chunk), err))
				if p115.IsFatalRiskError(err) {
					riskHalted = true
					break moveLoop
				}
				continue
			}
			if err := client.BatchMove(ctx, key.srcCID, fids, key.destCID); err != nil {
				failed += len(chunk)
				failedIDs = append(failedIDs, fids...)
				errs = append(errs, fmt.Sprintf("批量移动 %d 项（%s）失败：%v", len(chunk), sampleNames(chunk), err))
				if p115.IsFatalRiskError(err) {
					riskHalted = true
					break moveLoop
				}
				continue
			}
			wave.AfterBatch(ctx, len(chunk), func(total int) {
				s.store.AppendLog(ctx, "archive", "info", fmt.Sprintf("防风控波次休眠：已连续处理 %d 项，休眠 30 秒", total))
			})
			if len(renames) > 0 {
				renameErr := s.gateway.Acquire(ctx, p115.P1ActiveTask)
				if renameErr == nil {
					renameErr = client.BatchRename(ctx, key.destCID, renames)
				}
				if renameErr != nil {
					failed += len(renames)
					succeeded += len(chunk) - len(renames)
					errs = append(errs, fmt.Sprintf("已移动到新目录但批量重命名 %d 项（%s）失败：%v", len(renames), sampleNames(chunk), renameErr))
					for _, it := range chunk {
						if _, needRename := renames[it.FID]; !needRename {
							doneIDs = append(doneIDs, it.FID)
							appendRollback(it, key.destCID)
						} else {
							// File is already in key.destCID; record rollback with its un-renamed OriginalName and return updated source_cid.
							movedOnly := it
							movedOnly.ProposedName = it.OriginalName
							appendRollback(movedOnly, key.destCID)
							movedCIDUpdates[it.FID] = key.destCID
							failedIDs = append(failedIDs, it.FID)
						}
					}
					if p115.IsFatalRiskError(renameErr) {
						riskHalted = true
						break moveLoop
					}
					continue
				}
			}
			succeeded += len(chunk)
			doneIDs = append(doneIDs, fids...)
			for _, it := range chunk {
				appendRollback(it, key.destCID)
			}
		}
	}

	// Step 3: In-place renames grouped by srcCID in <= 50/batch chunks.
	if ctx.Err() == nil && !riskHalted && len(renameOnly) > 0 {
		bySrc := make(map[string][]WorkbenchPlanItem)
		for _, it := range renameOnly {
			if it.ProposedName == "" || it.ProposedName == it.OriginalName {
				succeeded++
				doneIDs = append(doneIDs, it.FID)
				continue
			}
			src := it.SourceCID
			if src == "" {
				src = req.SourceCID
			}
			bySrc[src] = append(bySrc[src], it)
		}
	renameLoop:
		for src, list := range bySrc {
			for start := 0; start < len(list); start += batchLimit {
				end := start + batchLimit
				if end > len(list) {
					end = len(list)
				}
				chunk := list[start:end]
				if batchIdx > 0 {
					select {
					case <-ctx.Done():
						errs = append(errs, "执行已取消")
						break renameLoop
					case <-time.After(1500 * time.Millisecond):
					}
				}
				batchIdx++
				rmap := make(map[string]string, len(chunk))
				for _, it := range chunk {
					rmap[it.FID] = it.ProposedName
				}
				if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
					failed += len(chunk)
					for _, it := range chunk {
						failedIDs = append(failedIDs, it.FID)
					}
					errs = append(errs, fmt.Sprintf("原地批量重命名 %d 项（%s）被限流：%v", len(chunk), sampleNames(chunk), err))
					if p115.IsFatalRiskError(err) {
						riskHalted = true
						break renameLoop
					}
					continue
				}
				if err := client.BatchRename(ctx, src, rmap); err != nil {
					failed += len(chunk)
					for _, it := range chunk {
						failedIDs = append(failedIDs, it.FID)
					}
					errs = append(errs, fmt.Sprintf("原地批量重命名 %d 项（%s）失败：%v", len(chunk), sampleNames(chunk), err))
					if p115.IsFatalRiskError(err) {
						riskHalted = true
						break renameLoop
					}
					continue
				}
				succeeded += len(chunk)
				for _, it := range chunk {
					doneIDs = append(doneIDs, it.FID)
					appendRollback(it, src)
				}
			}
		}
	}

	// Invalidate moved/deleted FIDs from the local plan path index cache so subsequent pulls stay fresh.
	if len(doneIDs) > 0 {
		movedSet := make(map[string]bool, len(doneIDs))
		for _, id := range doneIDs {
			movedSet[id] = true
		}
		s.invalidatePlanPathIndexPaths(ctx, req.SourceCID, movedSet)
	}

	// Phase 4: Risk-control-safe bottom-up empty folder cleanup (moved/trashed sub-folders & old date shells).
	cleanedEmptyDirs := 0
	if ctx.Err() == nil && !riskHalted && rulesCfg.ShouldAutoCleanEmptyDateShells() && len(doneIDs) > 0 {
		doneSet := make(map[string]bool, len(doneIDs))
		for _, id := range doneIDs {
			doneSet[id] = true
		}
		touchedDirs := map[string]bool{}
		for _, it := range toRun {
			if !doneSet[it.FID] {
				continue
			}
			src := strings.TrimSpace(it.SourceCID)
			if src != "" {
				touchedDirs[src] = true
			}
		}
		for dateCID := range touchedDateShells {
			touchedDirs[dateCID] = true
		}
		if len(touchedDirs) > 0 {
			var snap WorkbenchSnapshot
			_, _ = s.store.GetJSON(ctx, "workbench_last_snapshot", &snap)
			cleanedEmptyDirs = s.cleanEmptiedFoldersSafe(ctx, client, strings.TrimSpace(req.SourceCID), outputRoot, touchedDirs, touchedDateShells, snap.DirNodes)
		}
	}

	for _, e := range errs {
		s.store.AppendLog(ctx, "workbench", "error", e)
	}
	rollbackEncoded := ""
	undoRunID := ""
	if len(rollbackItems) > 0 {
		baseRoot := strings.TrimSpace(req.SourceCID)
		if baseRoot == "" {
			s.mu.RLock()
			baseRoot = strings.TrimSpace(s.p115.CloudRootCID)
			s.mu.RUnlock()
		}
		if baseRoot == "" {
			baseRoot = "0"
		}
		rbSummary := fmt.Sprintf("整理撤回（共 %d 项，%s）", len(rollbackItems), time.Now().Format("01-02 15:04"))
		undoRunID = s.appendUndoRun(ctx, req.RunID, baseRoot, rbSummary, rollbackItems)
		if enc, err := plan.Encode(plan.PlanDocument{
			Version: 1,
			RootCID: baseRoot,
			Summary: rbSummary,
			Items:   rollbackItems,
		}); err == nil {
			rollbackEncoded = enc
		}
	}
	// Incrementally update archive-library SHA1 index (0 extra 115 API calls!)
	if outputRoot != "" && succeeded > 0 {
		doneSet := make(map[string]bool, len(doneIDs))
		for _, id := range doneIDs {
			doneSet[id] = true
		}
		newSHA1 := map[string]string{}
		for _, it := range nonTrash {
			if doneSet[it.FID] && strings.TrimSpace(it.SHA1) != "" {
				rel := it.ProposedName
				if it.TargetSubdir != "" {
					rel = it.TargetSubdir + "/" + it.ProposedName
				}
				newSHA1[it.SHA1] = rel
			}
		}
		s.upsertOutputSHA1Index(ctx, outputRoot, newSHA1)
	}

	msg := fmt.Sprintf("分批归档完成：成功 %d 项，失败 %d 项", succeeded, failed)
	if canaryPaused {
		msg = fmt.Sprintf("分批试跑第 1 批完成（成功 %d / 失败 %d），余下 %d 项等待确认继续", succeeded, failed, remainingCount)
	}
	s.store.AppendLog(ctx, "workbench", "info", msg)
	s.bus.Publish(events.Event{Type: "workbench_done", Topic: "workbench", Message: msg})
	if !canaryPaused {
		s.notifyEvent(ctx, "archive", "Loom 归档完成", msg)
	}
	return map[string]any{
		"ok":                 failed == 0 && !riskHalted && ctx.Err() == nil,
		"risk_halted":        riskHalted,
		"succeeded":          succeeded,
		"failed":             failed,
		"canary_paused":      canaryPaused,
		"remaining_count":    remainingCount,
		"done_ids":           doneIDs,
		"failed_ids":         failedIDs,
		"moved_cid_updates":  movedCIDUpdates,
		"rollback_plan":      rollbackEncoded,
		"undo_run_id":        undoRunID,
		"cleaned_empty_dirs": cleanedEmptyDirs,
		"errors":             errs,
	}, http.StatusOK, nil
}

type cloudExtractParams struct {
	Pickcode           string
	FID                string
	SourceCID          string
	FileName           string
	ExplicitPassword   string
	OutputCID          string
	FallbackToSource   bool
	TaskDetailDefault  string
	TaskDetailDateFmt  string
	EmitLogAndEvent    bool
}

type cloudExtractError struct {
	HTTPStatus    int
	ExtractStatus string
	Message       string
}

func (e *cloudExtractError) Error() string { return e.Message }

func (s *Server) startCloudExtract(ctx context.Context, p cloudExtractParams) (string, error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return "", &cloudExtractError{HTTPStatus: http.StatusPreconditionFailed, Message: "请先配置 115 Cookie"}
	}
	if !s.cloudExtractMu.TryLock() {
		return "", &cloudExtractError{HTTPStatus: http.StatusConflict, Message: "当前已有云端解压任务在排队执行，请等待完成后再提交"}
	}
	defer s.cloudExtractMu.Unlock()

	unpackCfg := s.loadUnpackConfig(ctx)
	attempts := []string{p.ExplicitPassword}
	if p.ExplicitPassword == "" {
		for i, pwd := range unpackCfg.Passwords {
			if i >= extract.Cloud115MaxPasswordTries {
				break
			}
			attempts = append(attempts, pwd)
		}
	}

	var st string
	var err error
	for _, pwd := range attempts {
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
		}
		st, err = client.PrepareExtract(ctx, p.Pickcode, pwd)
		if err != nil {
			return "", &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: "提交云解压预处理失败：" + err.Error()}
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
				return "", &cloudExtractError{HTTPStatus: http.StatusRequestTimeout, Message: "请求已取消"}
			case <-time.After(wait):
			}
			if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
			}
			st, err = client.InspectExtract(ctx, p.Pickcode)
			if err != nil {
				return "", &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: "查询云解压预处理状态失败：" + err.Error()}
			}
		}
		if st == "success" || st == "failed" {
			break
		}
	}
	if st == "password" {
		return "", &cloudExtractError{HTTPStatus: http.StatusUnprocessableEntity, ExtractStatus: st, Message: "压缩包需要密码或密码错误"}
	}
	if st == "failed" {
		return "", &cloudExtractError{HTTPStatus: http.StatusUnprocessableEntity, ExtractStatus: st, Message: "115 云端解压预处理失败（格式不支持或包已损坏）"}
	}
	if st != "success" {
		return "", &cloudExtractError{HTTPStatus: http.StatusGatewayTimeout, ExtractStatus: st, Message: "115 云端准备解压超时，请稍后重试"}
	}

	targetCID := strings.TrimSpace(p.OutputCID)
	if targetCID == "" || targetCID == "0" {
		if strings.TrimSpace(unpackCfg.ExtractOutputCID) != "" {
			targetCID = strings.TrimSpace(unpackCfg.ExtractOutputCID)
		} else if p.FallbackToSource && strings.TrimSpace(p.SourceCID) != "" {
			targetCID = strings.TrimSpace(p.SourceCID)
		}
	}
	if targetCID == "" {
		targetCID = "0"
	}
	dateLabel := ""
	if unpackCfg.OutputDateDir == nil || *unpackCfg.OutputDateDir {
		today := time.Now().Format("2006-01-02")
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
		}
		if dateCID, derr := client.EnsureFolder(ctx, targetCID, today); derr == nil && dateCID != "" {
			targetCID = dateCID
			dateLabel = today
		}
	}

	if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
		return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
	}
	extractID, err := client.StartExtract(ctx, p.Pickcode, targetCID)
	if err != nil {
		return "", &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: "启动云端解压失败：" + err.Error()}
	}

	detailMsg := p.TaskDetailDefault
	if dateLabel != "" && p.TaskDetailDateFmt != "" {
		detailMsg = fmt.Sprintf(p.TaskDetailDateFmt, dateLabel)
	}
	taskTitle := strings.TrimSpace(p.FileName)
	if taskTitle == "" {
		taskTitle = p.Pickcode
	}
	sourceMeta := p.Pickcode
	if strings.TrimSpace(p.FID) != "" && strings.TrimSpace(p.SourceCID) != "" {
		sourceMeta = fmt.Sprintf("%s|%s|%s", p.Pickcode, strings.TrimSpace(p.FID), strings.TrimSpace(p.SourceCID))
	}
	_, _ = s.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: sourceMeta,
		Identity:  extractID,
		Title:     fmt.Sprintf("云端解压：%s", taskTitle),
		Status:    "running",
		Stage:     "extract_poll",
		Detail:    detailMsg,
		TargetCID: targetCID,
	})
	if p.EmitLogAndEvent {
		s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("已提交 115 云端解压任务（extract_id=%s）", extractID))
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交 115 云端解压任务，后台自动追踪进度"})
	}
	return extractID, nil
}

func (s *Server) handleCloudExtract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pickcode  string `json:"pickcode"`
		FID       string `json:"fid"`
		SourceCID string `json:"source_cid"`
		OutputCID string `json:"output_cid"`
		Password  string `json:"password"`
		FileName  string `json:"file_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	req.Pickcode = strings.TrimSpace(req.Pickcode)
	if req.Pickcode == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少 pickcode"})
		return
	}
	extractID, err := s.startCloudExtract(r.Context(), cloudExtractParams{
		Pickcode:          req.Pickcode,
		FID:               req.FID,
		SourceCID:         req.SourceCID,
		FileName:          req.FileName,
		ExplicitPassword:  req.Password,
		OutputCID:         req.OutputCID,
		TaskDetailDefault: "115 云端解压进行中，后台将自动同步完成状态",
		TaskDetailDateFmt: "115 云端解压至 %s 日期目录，后台自动追踪进度",
		EmitLogAndEvent:   true,
	})
	if err != nil {
		if ce, ok := err.(*cloudExtractError); ok {
			payload := map[string]any{"error": ce.Message}
			if ce.ExtractStatus != "" {
				payload["status"] = ce.ExtractStatus
			}
			writeJSON(w, ce.HTTPStatus, payload)
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "extract_id": extractID})
}


func isProtectedSystemDirName(name string) bool {
	switch strings.TrimSpace(name) {
	case "归档区", "解压输出", "离线下载", "原压缩包归档", "原包留存", "异常待查", "历史归档":
		return true
	default:
		return false
	}
}

// cleanEmptiedFoldersSafe verifies and deletes emptied sub-folders bottom-up with strict 115 risk-control guards:
// - Uses P2Background gateway priority + 650ms pacing + hard cap of 20 probes per execute batch.
// - Aborts immediately on 115 circuit-breaker or fatal risk errors (never impacts already-completed moves).
// - Groups sibling empty folders by ParentCID to delete in a single batched BatchDelete call per level.
// - Strictly protects source root, output root, system work dirs, active offline target dirs, and today's date dir.
func (s *Server) cleanEmptiedFoldersSafe(
	ctx context.Context,
	client *p115.Client,
	reqSourceCID, outputRoot string,
	touchedDirs map[string]bool,
	touchedDateShells map[string]string,
	dirNodes map[string]SnapshotDirNode,
) int {
	if len(touchedDirs) == 0 || client == nil {
		return 0
	}

	todayStr := time.Now().Format("2006-01-02")
	unpackCfg := s.loadUnpackConfig(ctx)
	s.mu.RLock()
	cloudRootCID := strings.TrimSpace(s.p115.CloudRootCID)
	offlineCID := strings.TrimSpace(s.p115.OfflineCID)
	s.mu.RUnlock()

	protectedCIDs := map[string]bool{"": true, "0": true}
	for _, c := range []string{
		reqSourceCID,
		outputRoot,
		cloudRootCID,
		offlineCID,
		strings.TrimSpace(unpackCfg.ExtractOutputCID),
		strings.TrimSpace(unpackCfg.OriginalArchiveCID),
	} {
		if c != "" {
			protectedCIDs[c] = true
		}
	}
	if activeTasks, err := s.store.ListActiveOfflineTasks(ctx); err == nil {
		for _, at := range activeTasks {
			if tc := strings.TrimSpace(at.TargetCID); tc != "" {
				protectedCIDs[tc] = true
			}
		}
	}

	resolveNode := func(cid string) (SnapshotDirNode, bool) {
		if dirNodes != nil {
			if n, ok := dirNodes[cid]; ok && strings.TrimSpace(n.ParentCID) != "" {
				return n, true
			}
		}
		if dateName, ok := touchedDateShells[cid]; ok && reqSourceCID != "" {
			return SnapshotDirNode{
				CID:       cid,
				ParentCID: reqSourceCID,
				Name:      dateName,
				Depth:     1,
			}, true
		}
		return SnapshotDirNode{}, false
	}

	canClean := func(n SnapshotDirNode) bool {
		if protectedCIDs[n.CID] || n.Protected || strings.TrimSpace(n.ParentCID) == "" {
			return false
		}
		if isProtectedSystemDirName(n.Name) {
			return false
		}
		if reStrictDateDir.MatchString(n.Name) && n.Name >= todayStr {
			return false
		}
		return true
	}

	pending := make(map[string]SnapshotDirNode)
	for cid := range touchedDirs {
		if n, ok := resolveNode(cid); ok && canClean(n) {
			pending[cid] = n
		}
	}

	const maxProbes = 20
	const probeInterval = 650 * time.Millisecond
	probes := 0
	cleaned := 0
	cleanedNames := make([]string, 0, 8)

	for len(pending) > 0 && probes < maxProbes {
		if ctx.Err() != nil || s.gov.CircuitErr(time.Now()) != nil {
			break
		}
		maxDepth := -1
		for _, n := range pending {
			if n.Depth > maxDepth {
				maxDepth = n.Depth
			}
		}
		levelNodes := make([]SnapshotDirNode, 0, len(pending))
		for cid, n := range pending {
			if n.Depth == maxDepth {
				levelNodes = append(levelNodes, n)
				delete(pending, cid)
			}
		}
		sort.Slice(levelNodes, func(i, j int) bool { return levelNodes[i].CID < levelNodes[j].CID })

		emptyByParent := make(map[string][]SnapshotDirNode)
		for _, n := range levelNodes {
			if probes >= maxProbes || ctx.Err() != nil || s.gov.CircuitErr(time.Now()) != nil {
				break
			}
			if probes > 0 {
				select {
				case <-ctx.Done():
					return cleaned
				case <-time.After(probeInterval):
				}
			}
			if err := s.gateway.Acquire(ctx, p115.P2Background); err != nil {
				return cleaned
			}
			probes++
			page, err := client.Files(ctx, n.CID, 0)
			if err != nil {
				if p115.IsFatalRiskError(err) {
					return cleaned
				}
				continue
			}
			if len(page.Files) == 0 {
				emptyByParent[n.ParentCID] = append(emptyByParent[n.ParentCID], n)
			}
		}

		for parentCID, nodes := range emptyByParent {
			if ctx.Err() != nil || s.gov.CircuitErr(time.Now()) != nil {
				break
			}
			for start := 0; start < len(nodes); start += 50 {
				end := start + 50
				if end > len(nodes) {
					end = len(nodes)
				}
				batch := nodes[start:end]
				fids := make([]string, 0, len(batch))
				for _, bn := range batch {
					fids = append(fids, bn.CID)
				}
				if err := s.gateway.Acquire(ctx, p115.P2Background); err != nil {
					return cleaned
				}
				if err := client.BatchDelete(ctx, parentCID, fids); err != nil {
					if p115.IsFatalRiskError(err) {
						return cleaned
					}
					continue
				}
				cleaned += len(batch)
				for _, bn := range batch {
					if len(cleanedNames) < 5 && bn.Name != "" {
						cleanedNames = append(cleanedNames, bn.Name)
					}
				}
				if pn, ok := resolveNode(parentCID); ok && canClean(pn) {
					pending[parentCID] = pn
				}
			}
		}
	}

	if cleaned > 0 {
		sample := strings.Join(cleanedNames, "、")
		if cleaned > len(cleanedNames) && sample != "" {
			sample += " 等"
		}
		s.store.AppendLog(ctx, "workbench", "info", fmt.Sprintf("Phase 4 已自动清理 %d 个搬空的空文件夹（%s）", cleaned, sample))
	}
	return cleaned
}
