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
	CloudFailureAction  string   `json:"cloud_failure_action"` // confirm_local | auto_local | move_failed
	ExtractOutputCID    string   `json:"extract_output_cid"`
	ExtractOutputName   string   `json:"extract_output_name,omitempty"`
	OriginalArchiveCID  string   `json:"original_archive_cid,omitempty"`
	KeepOriginalArchive bool     `json:"keep_original_archive"`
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
	ExtractRoute   extract.RouteKind  `json:"extract_route,omitempty"`
	Selected       bool               `json:"selected"`
}

func (s *Server) loadUnpackConfig(ctx context.Context) UnpackConfig {
	cfg := UnpackConfig{
		AutoExtractOffline:  boolPtr(true),
		OutputDateDir:       boolPtr(true),
		SquashRoot:          boolPtr(true),
		OriginalAction:      "archive",
		CloudFailureAction:  "confirm_local",
		KeepOriginalArchive: true,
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
		if cfg.KeepOriginalArchive {
			cfg.OriginalAction = "archive"
		} else {
			cfg.OriginalAction = "delete"
		}
	}
	cfg.KeepOriginalArchive = cfg.OriginalAction != "delete"
	switch cfg.CloudFailureAction {
	case "confirm_local", "auto_local", "move_failed":
	default:
		cfg.CloudFailureAction = "confirm_local"
	}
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
	switch req.CloudFailureAction {
	case "confirm_local", "auto_local", "move_failed":
	default:
		req.CloudFailureAction = "confirm_local"
	}
	persisted := UnpackConfig{
		AutoExtractOffline:  req.AutoExtractOffline,
		OutputDateDir:       req.OutputDateDir,
		SquashRoot:          req.SquashRoot,
		OriginalAction:      req.OriginalAction,
		CloudFailureAction:  req.CloudFailureAction,
		ExtractOutputCID:    strings.TrimSpace(req.ExtractOutputCID),
		ExtractOutputName:   strings.TrimSpace(req.ExtractOutputName),
		OriginalArchiveCID:  origArchCID,
		KeepOriginalArchive: req.OriginalAction != "delete",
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
		yr := cfg.MatchFolderYearOverride(relPath)
		if yr == 0 {
			yr = extractYearFromName(name)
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
		cat := cats[i]
		if cat.Mode == "fallback" || cat.Mode == "junk" || cat.Mode == "quarantine" {
			continue
		}
		if cat.Mode == "date_tree" && dateTreeCat == nil {
			cCopy := cat
			dateTreeCat = &cCopy
			continue
		}
		baseTarget := strings.Trim(cat.TargetPath, "/")
		if baseTarget == "" {
			baseTarget = cat.Name
		}
		if len(cat.SubRules) > 0 && (cat.Mode == "keyword_sub" || (cat.Mode == "archive" && hasExtMatch(ext, cat.Extensions))) {
			for _, sr := range cat.SubRules {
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

	// 4. Date-Tree classification (YYYY年/YYYY-MM or undated review bucket)
	if dateTreeCat != nil {
		baseTarget := strings.Trim(dateTreeCat.TargetPath, "/")
		if baseTarget == "" {
			baseTarget = dateTreeCat.Name
		}
		yr, mo := extractYearMonthFromName(name)
		if yr == 0 {
			yr = cfg.MatchFolderYearOverride(relPath)
		}
		if yr > 1990 && mo >= 1 && mo <= 12 {
			return dateTreeCat.Name, fmt.Sprintf("%s/%d年/%04d-%02d", baseTarget, yr, yr, mo), "move", false
		}
		if yr > 1990 {
			return dateTreeCat.Name, fmt.Sprintf("%s/%d年/未标注月份", baseTarget, yr), "move", false
		}
		return dateTreeCat.Name, baseTarget + "/未标注日期/未标注年份_有文字描述", "move", true
	}

	return "默认归档", "", "move", false
}

func extractYearMonthFromName(name string) (int, int) {
	yr := extractYearFromName(name)
	if yr == 0 {
		return 0, 0
	}
	yrStr := fmt.Sprintf("%d", yr)
	idx := strings.Index(name, yrStr)
	if idx >= 0 && idx+4 < len(name) {
		rest := name[idx+4:]
		if len(rest) >= 3 && (rest[0] == '-' || rest[0] == '.' || rest[0] == '_' || rest[0] == '/') {
			if rest[1] >= '0' && rest[1] <= '9' && rest[2] >= '0' && rest[2] <= '9' {
				m := int(rest[1]-'0')*10 + int(rest[2]-'0')
				if m >= 1 && m <= 12 {
					return yr, m
				}
			}
		} else if len(rest) >= 2 && rest[0] >= '0' && rest[0] <= '1' && rest[1] >= '0' && rest[1] <= '9' {
			m := int(rest[0]-'0')*10 + int(rest[1]-'0')
			if m >= 1 && m <= 12 {
				return yr, m
			}
		}
	}
	return yr, 0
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

func extractYearFromName(name string) int {
	for i := 0; i+4 <= len(name); i++ {
		sub := name[i : i+4]
		if (sub[0] == '1' && sub[1] == '9') || (sub[0] == '2' && sub[1] == '0') {
			if sub[2] >= '0' && sub[2] <= '9' && sub[3] >= '0' && sub[3] <= '9' {
				yr := int(sub[0]-'0')*1000 + int(sub[1]-'0')*100 + int(sub[2]-'0')*10 + int(sub[3]-'0')
				if yr >= 1995 && yr <= 2035 {
					return yr
				}
			}
		}
	}
	return 0
}

func (s *Server) scanWorkbenchItems(ctx context.Context, rawCID string) ([]WorkbenchPlanItem, error) {
	s.mu.RLock()
	client := s.client
	rootCID := s.p115.CloudRootCID
	s.mu.RUnlock()
	if client == nil {
		return nil, fmt.Errorf("请先配置 115 Cookie")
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
		return nil, err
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

	listDir := func(dirCID string) ([]p115.CloudFile, error) {
		var out []p115.CloudFile
		offset := 0
		for pageNum := 0; pageNum < 5; pageNum++ {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if err := s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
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
		return out, nil
	}

	topFiles, err := listDir(scanCID)
	if err != nil {
		return nil, err
	}

	// Auto-drill into YYYY-MM-DD date folders (e.g. under 解压输出) so date shells themselves are never moved as media.
	type scannedEntry struct {
		file      p115.CloudFile
		parentCID string
		relPrefix string
	}
	entries := make([]scannedEntry, 0, len(topFiles))
	dateDrills := 0
	for _, f := range topFiles {
		if f.IsDir && f.FID != "" && reStrictDateDir.MatchString(f.Name) && dateDrills < 30 {
			dateDrills++
			if subFiles, serr := listDir(f.FID); serr == nil {
				for _, sf := range subFiles {
					entries = append(entries, scannedEntry{
						file:      sf,
						parentCID: f.FID,
						relPrefix: f.Name,
					})
				}
				continue
			}
		}
		entries = append(entries, scannedEntry{file: f, parentCID: scanCID, relPrefix: ""})
	}

	items := make([]WorkbenchPlanItem, 0, len(entries))
	peeks := 0
	for _, ent := range entries {
		if ctx.Err() != nil {
			return items, ctx.Err()
		}
		f := ent.file
		origPath := f.Name
		if ent.relPrefix != "" {
			origPath = ent.relPrefix + "/" + f.Name
		}
		cleanName := archive.CleanNameWithOptions(f.Name, f.IsDir, "", rulesCfg.StripPrefixes, rulesCfg.CleanOptions)
		if cleanName == "" {
			cleanName = f.Name
		}
		cleanName = archive.SafeTruncateFilename(cleanName, archive.DefaultMaxFilenameBytes)
		catName, targetSub, actType, revReq := matchCategory(f.Name, origPath, f.SHA1, f.Size, f.IsDir, rulesCfg, junkSHA1)
		isLocked := lockedCIDs[ent.parentCID] || (f.IsDir && lockedCIDs[f.FID])

		item := WorkbenchPlanItem{
			FID:            f.FID,
			CID:            f.FID,
			SourceCID:      ent.parentCID,
			IsDir:          f.IsDir,
			OriginalPath:   origPath,
			OriginalName:   f.Name,
			ProposedName:   cleanName,
			Size:           f.Size,
			SHA1:           f.SHA1,
			Pickcode:       f.Pickcode,
			ActionType:     actType,
			Category:       catName,
			TargetSubdir:   targetSub,
			ReviewRequired: revReq,
			Locked:         isLocked,
			Selected:       !isLocked,
		}
		if isLocked {
			item.Reason = "该目录有活跃离线/解压任务，已自动锁定防误搬"
		}

		if f.IsDir && f.FID != "" {
			if peeks >= maxFolderPeeks {
				item.BundleKind = archive.BundleMixed
				item.Atomic = true
				item.Reason = "子目录数量超过单次探测上限（30），已保守按整目录保留"
			} else {
				peeks++
				var subEntries []archive.BundleEntry
				if err := s.gateway.Acquire(ctx, p115.P0Interactive); err == nil {
					if subPage, err := client.Files(ctx, f.FID, 0); err == nil {
						for _, sf := range subPage.Files {
							subEntries = append(subEntries, archive.BundleEntry{
								RelPath: sf.Name,
								Size:    sf.Size,
								IsDir:   sf.IsDir,
							})
						}
					}
				}
				plan := archive.ClassifyBundle(subEntries, archive.ClassifyOptions{SplitPhotoSet: rulesCfg.SplitPhotoSet || unpackCfg.SplitPhotoSet})
				item.BundleKind = plan.Kind
				item.Atomic = plan.Atomic
				item.Reason = plan.Reason
			}
		} else {
			plan := archive.ClassifyBundle([]archive.BundleEntry{{RelPath: f.Name, Size: f.Size, IsDir: false}}, archive.ClassifyOptions{SplitPhotoSet: rulesCfg.SplitPhotoSet || unpackCfg.SplitPhotoSet})
			item.BundleKind = plan.Kind
			item.Atomic = plan.Atomic
			item.Reason = plan.Reason
			if plan.Kind == archive.BundleArchive {
				dec := extract.DecideRoute(extract.RouteInput{
					Filename:           f.Name,
					SizeBytes:          f.Size,
					PasswordCandidates: len(unpackCfg.Passwords),
				})
				item.ExtractRoute = dec.Route
				item.Reason = dec.Reason
			}
		}

		items = append(items, item)
	}
	return items, nil
}

func (s *Server) handleWorkbenchScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CID string `json:"cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	items, err := s.scanWorkbenchItems(r.Context(), req.CID)
	if err != nil {
		code := http.StatusBadGateway
		if strings.Contains(err.Error(), "Cookie") {
			code = http.StatusPreconditionFailed
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	scanCID := strings.TrimSpace(req.CID)
	s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("扫描目录 CID %s 完成，共 %d 项待预览", scanCID, len(items)))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"source_cid": scanCID,
		"items":      items,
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

func (s *Server) handleWorkbenchExecute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceCID    string              `json:"source_cid"`
		OutputCID    string              `json:"output_cid"`
		Canary       bool                `json:"canary"`
		CanaryLimit  int                 `json:"canary_limit"`
		ConfirmTrash bool                `json:"confirm_trash"`
		Items        []WorkbenchPlanItem `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}
	if !s.workbenchExecMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前已有归档任务在执行中，请等待完成后再提交"})
		return
	}
	defer s.workbenchExecMu.Unlock()

	rulesCfg, _ := s.store.LoadRules(r.Context())
	outputRoot := strings.TrimSpace(req.OutputCID)
	if outputRoot == "" {
		outputRoot = strings.TrimSpace(rulesCfg.DefaultOutputRootCID)
	}

	selected := make([]WorkbenchPlanItem, 0, len(req.Items))
	seenTarget := make(map[string]bool, len(req.Items))
	for _, it := range req.Items {
		if !it.Selected {
			continue
		}
		cleanSub, err := plan.SanitizeRelPath(it.TargetSubdir)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": it.OriginalName + ": " + err.Error()})
			return
		}
		it.TargetSubdir = cleanSub
		newName := archive.SafeTruncateFilename(strings.TrimSpace(it.ProposedName), archive.DefaultMaxFilenameBytes)
		if newName == "" {
			newName = it.OriginalName
		}
		if err := plan.ValidateBasename(newName); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": it.OriginalName + ": " + err.Error()})
			return
		}
		it.ProposedName = newName
		baseKey := outputRoot
		if baseKey == "" {
			baseKey = strings.TrimSpace(req.SourceCID)
		}
		if baseKey == "" {
			baseKey = strings.TrimSpace(it.SourceCID)
		}
		key := strings.ToLower(baseKey + "/" + cleanSub + "::" + newName)
		if seenTarget[key] {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("目标目录存在重名冲突：%s/%s", cleanSub, newName)})
			return
		}
		seenTarget[key] = true
		selected = append(selected, it)
	}

	if len(selected) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "succeeded": 0, "failed": 0})
		return
	}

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
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "包含直删 115 回收站的垃圾文件，请先勾选二次确认后再执行"})
		return
	}
	if len(trashBySrc) > 0 {
		junkSHA1 := map[string]string{}
		_, _ = s.store.GetJSON(r.Context(), "junk_sha1_blacklist", &junkSHA1)
		shaChanged := false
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
				if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
					failed += len(fids)
					failedIDs = append(failedIDs, fids...)
					errs = append(errs, "直删垃圾被限流："+err.Error())
					continue
				}
				if err := client.BatchDelete(r.Context(), src, fids); err != nil {
					failed += len(fids)
					failedIDs = append(failedIDs, fids...)
					errs = append(errs, fmt.Sprintf("直删 %d 个垃圾文件失败：%v", len(fids), err))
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
			_ = s.store.SetJSON(r.Context(), "junk_sha1_blacklist", junkSHA1)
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
	renameOnly := make([]WorkbenchPlanItem, 0)

	for _, it := range nonTrash {
		if idx := strings.Index(it.OriginalPath, "/"); idx > 0 {
			prefix := it.OriginalPath[:idx]
			if reStrictDateDir.MatchString(prefix) && prefix < todayStr && strings.TrimSpace(it.SourceCID) != "" {
				touchedDateShells[strings.TrimSpace(it.SourceCID)] = prefix
			}
		}
		if r.Context().Err() != nil {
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
				err := callWithBusyRetry(r.Context(), func() error {
					if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
						return err
					}
					var e error
					nextCID, e = client.EnsureFolder(r.Context(), destCID, seg)
					return e
				})
				if err != nil {
					errs = append(errs, it.OriginalName+" 创建目录失败: "+err.Error())
					destCID = ""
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
			moveGroups[k] = append(moveGroups[k], it)
		} else {
			renameOnly = append(renameOnly, it)
		}
	}

	// Step 2: Execute grouped BatchMove (<= 50/batch, 1.5s pacing; client already retries 990009), then BatchRename.
	batchIdx := 0
moveLoop:
	for key, group := range moveGroups {
		for start := 0; start < len(group); start += batchLimit {
			end := start + batchLimit
			if end > len(group) {
				end = len(group)
			}
			chunk := group[start:end]
			if batchIdx > 0 {
				select {
				case <-r.Context().Done():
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
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				failed += len(chunk)
				failedIDs = append(failedIDs, fids...)
				errs = append(errs, fmt.Sprintf("批量移动 %d 项（%s）被限流暂停：%v", len(chunk), sampleNames(chunk), err))
				continue
			}
			if err := client.BatchMove(r.Context(), key.srcCID, fids, key.destCID); err != nil {
				failed += len(chunk)
				failedIDs = append(failedIDs, fids...)
				errs = append(errs, fmt.Sprintf("批量移动 %d 项（%s）失败：%v", len(chunk), sampleNames(chunk), err))
				continue
			}
			if len(renames) > 0 {
				renameErr := s.gateway.Acquire(r.Context(), p115.P1ActiveTask)
				if renameErr == nil {
					renameErr = client.BatchRename(r.Context(), key.destCID, renames)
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
							// File is already in key.destCID; return updated source_cid so retry runs in-place rename.
							movedCIDUpdates[it.FID] = key.destCID
							failedIDs = append(failedIDs, it.FID)
						}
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
	if r.Context().Err() == nil && len(renameOnly) > 0 {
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
					case <-r.Context().Done():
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
				if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
					failed += len(chunk)
					for _, it := range chunk {
						failedIDs = append(failedIDs, it.FID)
					}
					errs = append(errs, fmt.Sprintf("原地批量重命名 %d 项（%s）被限流：%v", len(chunk), sampleNames(chunk), err))
					continue
				}
				if err := client.BatchRename(r.Context(), src, rmap); err != nil {
					failed += len(chunk)
					for _, it := range chunk {
						failedIDs = append(failedIDs, it.FID)
					}
					errs = append(errs, fmt.Sprintf("原地批量重命名 %d 项（%s）失败：%v", len(chunk), sampleNames(chunk), err))
				} else {
					succeeded += len(chunk)
					for _, it := range chunk {
						doneIDs = append(doneIDs, it.FID)
						appendRollback(it, src)
					}
				}
			}
		}
	}

	// Phase 4: Safely delete emptied old YYYY-MM-DD date shells (< today) if auto_clean_empty_date_shells is enabled.
	if rulesCfg.ShouldAutoCleanEmptyDateShells() && len(touchedDateShells) > 0 && strings.TrimSpace(req.SourceCID) != "" && failed == 0 {
		for dateCID, dateName := range touchedDateShells {
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				break
			}
			page, err := client.Files(r.Context(), dateCID, 0)
			if err == nil && len(page.Files) == 0 {
				if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err == nil {
					if derr := client.BatchDelete(r.Context(), strings.TrimSpace(req.SourceCID), []string{dateCID}); derr == nil {
						s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("Phase 4 已自动清理搬空的旧日期壳：%s", dateName))
					}
				}
			}
		}
	}

	for _, e := range errs {
		s.store.AppendLog(r.Context(), "workbench", "error", e)
	}
	rollbackEncoded := ""
	if len(rollbackItems) > 0 {
		baseRoot := strings.TrimSpace(req.SourceCID)
		if outputRoot != "" {
			baseRoot = outputRoot
		}
		if enc, err := plan.Encode(plan.PlanDocument{
			Version: 1,
			RootCID: baseRoot,
			Summary: fmt.Sprintf("回滚方案（共 %d 项，生成于 %s）", len(rollbackItems), time.Now().Format("2006-01-02 15:04")),
			Items:   rollbackItems,
		}); err == nil {
			rollbackEncoded = enc
		}
	}

	msg := fmt.Sprintf("分批归档完成：成功 %d 项，失败 %d 项", succeeded, failed)
	if canaryPaused {
		msg = fmt.Sprintf("分批试跑第 1 批完成（成功 %d / 失败 %d），余下 %d 项等待确认继续", succeeded, failed, remainingCount)
	}
	s.store.AppendLog(r.Context(), "workbench", "info", msg)
	s.bus.Publish(events.Event{Type: "workbench_done", Topic: "workbench", Message: msg})
	if !canaryPaused {
		s.notifyEvent(r.Context(), "archive", "Loom 归档完成", msg)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                failed == 0,
		"succeeded":         succeeded,
		"failed":            failed,
		"canary_paused":     canaryPaused,
		"remaining_count":   remainingCount,
		"done_ids":          doneIDs,
		"failed_ids":        failedIDs,
		"moved_cid_updates": movedCIDUpdates,
		"rollback_plan":     rollbackEncoded,
		"errors":            errs,
	})
}

func (s *Server) handleCloudExtract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pickcode  string `json:"pickcode"`
		OutputCID string `json:"output_cid"`
		Password  string `json:"password"`
		FileName  string `json:"file_name"`
		FID       string `json:"fid"`
		SourceCID string `json:"source_cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	req.Pickcode = strings.TrimSpace(req.Pickcode)
	req.OutputCID = strings.TrimSpace(req.OutputCID)
	if req.Pickcode == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pickcode 不能为空"})
		return
	}

	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}

	if !s.cloudExtractMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前已有云端解压任务在排队执行，请等待完成后再提交"})
		return
	}
	defer s.cloudExtractMu.Unlock()

	unpackCfg := s.loadUnpackConfig(r.Context())

	// Build password attempts: explicit password first, else empty + up to 3 saved passwords.
	attempts := []string{req.Password}
	if req.Password == "" {
		for i, p := range unpackCfg.Passwords {
			if i >= extract.Cloud115MaxPasswordTries {
				break
			}
			attempts = append(attempts, p)
		}
	}

	var st string
	var err error
	for _, pwd := range attempts {
		if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		st, err = client.PrepareExtract(r.Context(), req.Pickcode, pwd)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "提交云解压预处理失败：" + err.Error()})
			return
		}
		if st == "password" {
			continue
		}
		for _, wait := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
			if st == "success" || st == "password" || st == "failed" {
				break
			}
			select {
			case <-r.Context().Done():
				writeJSON(w, http.StatusRequestTimeout, map[string]any{"error": "请求已取消"})
				return
			case <-time.After(wait):
			}
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
				return
			}
			st, err = client.InspectExtract(r.Context(), req.Pickcode)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": "查询云解压预处理状态失败：" + err.Error()})
				return
			}
		}
		if st == "success" || st == "failed" {
			break
		}
	}
	if st == "password" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "压缩包需要密码或密码错误", "status": st})
		return
	}
	if st == "failed" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "115 云端解压预处理失败（格式不支持或包已损坏）", "status": st})
		return
	}
	if st != "success" {
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{"error": "115 云端准备解压超时，请稍后重试", "status": st})
		return
	}

	targetCID := req.OutputCID
	if targetCID == "" || targetCID == "0" {
		if strings.TrimSpace(unpackCfg.ExtractOutputCID) != "" {
			targetCID = strings.TrimSpace(unpackCfg.ExtractOutputCID)
		}
	}
	if targetCID == "" {
		targetCID = "0"
	}
	dateLabel := ""
	if unpackCfg.OutputDateDir == nil || *unpackCfg.OutputDateDir {
		today := time.Now().Format("2006-01-02")
		if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		if dateCID, derr := client.EnsureFolder(r.Context(), targetCID, today); derr == nil && dateCID != "" {
			targetCID = dateCID
			dateLabel = today
		}
	}

	if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
		return
	}
	extractID, err := client.StartExtract(r.Context(), req.Pickcode, targetCID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "启动云端解压失败：" + err.Error()})
		return
	}

	detailMsg := "115 云端解压进行中，后台将自动同步完成状态"
	if dateLabel != "" {
		detailMsg = fmt.Sprintf("115 云端解压至 %s 日期目录，后台自动追踪进度", dateLabel)
	}
	taskTitle := strings.TrimSpace(req.FileName)
	if taskTitle == "" {
		taskTitle = req.Pickcode
	}
	sourceMeta := req.Pickcode
	if strings.TrimSpace(req.FID) != "" && strings.TrimSpace(req.SourceCID) != "" {
		sourceMeta = fmt.Sprintf("%s|%s|%s", req.Pickcode, strings.TrimSpace(req.FID), strings.TrimSpace(req.SourceCID))
	}
	_, _ = s.store.CreateTask(r.Context(), storage.Task{
		Kind:      "extract",
		SourceURI: sourceMeta,
		Identity:  extractID,
		Title:     fmt.Sprintf("云端解压：%s", taskTitle),
		Status:    "running",
		Stage:     "extract_poll",
		Detail:    detailMsg,
		TargetCID: targetCID,
	})
	s.store.AppendLog(r.Context(), "extract", "info", fmt.Sprintf("已提交 115 云端解压任务（extract_id=%s）", extractID))
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交 115 云端解压任务，后台自动追踪进度"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "extract_id": extractID})
}
