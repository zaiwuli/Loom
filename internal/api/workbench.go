package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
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
	OutputDateDir       *bool    `json:"output_date_dir"`
	SquashRoot          *bool    `json:"squash_root"`
	OriginalAction      string   `json:"original_action"`      // archive | keep | delete
	CloudFailureAction  string   `json:"cloud_failure_action"` // confirm_local | auto_local | move_failed
	ExtractOutputCID    string   `json:"extract_output_cid"`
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
	Size         int64              `json:"size"`
	Pickcode     string             `json:"pickcode,omitempty"`
	BundleKind   archive.BundleKind `json:"bundle_kind"`
	Atomic       bool               `json:"atomic"`
	Category     string             `json:"category"`
	TargetSubdir string             `json:"target_subdir"`
	Reason       string             `json:"reason"`
	ExtractRoute extract.RouteKind  `json:"extract_route,omitempty"`
	Selected     bool               `json:"selected"`
}

func (s *Server) loadUnpackConfig(ctx context.Context) UnpackConfig {
	cfg := UnpackConfig{
		OutputDateDir:       boolPtr(true),
		SquashRoot:          boolPtr(true),
		OriginalAction:      "archive",
		CloudFailureAction:  "confirm_local",
		KeepOriginalArchive: true,
		Passwords:           []string{},
	}
	_, _ = s.store.GetJSON(ctx, "unpack_config", &cfg)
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
	cleaned := make([]string, 0, len(req.Passwords))
	seen := make(map[string]bool, len(req.Passwords))
	for _, p := range req.Passwords {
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
		OutputDateDir:       req.OutputDateDir,
		SquashRoot:          req.SquashRoot,
		OriginalAction:      req.OriginalAction,
		CloudFailureAction:  req.CloudFailureAction,
		ExtractOutputCID:    strings.TrimSpace(req.ExtractOutputCID),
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

func matchCategory(name string, cfg archive.RuleConfig) (string, string) {
	lower := strings.ToLower(name)
	for _, cat := range cfg.Categories {
		if !cat.Enabled || cat.Mode == "fallback" || cat.Mode == "junk" {
			continue
		}
		for _, kw := range cat.Keywords {
			kw = strings.TrimSpace(strings.ToLower(kw))
			if kw != "" && strings.Contains(lower, kw) {
				return cat.Name, strings.Trim(cat.TargetPath, "/")
			}
		}
		ext := strings.ToLower(filepath.Ext(name))
		for _, e := range cat.Extensions {
			if ext != "" && strings.EqualFold(strings.TrimSpace(e), ext) {
				return cat.Name, strings.Trim(cat.TargetPath, "/")
			}
		}
	}
	return "默认归档", ""
}

func (s *Server) handleWorkbenchScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CID string `json:"cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	s.mu.RLock()
	client := s.client
	rootCID := s.p115.CloudRootCID
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}

	scanCID := strings.TrimSpace(req.CID)
	if scanCID == "" {
		scanCID = strings.TrimSpace(rootCID)
	}
	if scanCID == "" {
		scanCID = "0"
	}

	rulesCfg, err := s.store.LoadRules(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	unpackCfg := s.loadUnpackConfig(r.Context())

	var files []p115.CloudFile
	offset := 0
	for pageNum := 0; pageNum < 5; pageNum++ {
		if r.Context().Err() != nil {
			return
		}
		if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		page, err := client.Files(r.Context(), scanCID, offset)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		files = append(files, page.Files...)
		if page.NextOffset == nil || *page.NextOffset <= offset {
			break
		}
		offset = *page.NextOffset
	}

	items := make([]WorkbenchPlanItem, 0, len(files))
	peeks := 0
	for _, f := range files {
		if r.Context().Err() != nil {
			return
		}
		cleanName := archive.CleanNameWithOptions(f.Name, f.IsDir, "", rulesCfg.StripPrefixes, rulesCfg.CleanOptions)
		if cleanName == "" {
			cleanName = f.Name
		}
		cleanName = archive.SafeTruncateFilename(cleanName, archive.DefaultMaxFilenameBytes)
		catName, targetSub := matchCategory(f.Name, rulesCfg)

		// Note: p115.Client.Files returns f.FID as the item's own ID (including folder CID) and f.CID as parent CID.
		item := WorkbenchPlanItem{
			FID:          f.FID,
			CID:          f.FID,
			SourceCID:    scanCID,
			IsDir:        f.IsDir,
			OriginalPath: f.Name,
			OriginalName: f.Name,
			ProposedName: cleanName,
			Size:         f.Size,
			Pickcode:     f.Pickcode,
			Category:     catName,
			TargetSubdir: targetSub,
			Selected:     true,
		}

		if f.IsDir && f.FID != "" {
			if peeks >= maxFolderPeeks {
				item.BundleKind = archive.BundleMixed
				item.Atomic = true
				item.Reason = "子目录数量超过单次探测上限（30），已保守按整目录保留"
			} else {
				peeks++
				var subEntries []archive.BundleEntry
				if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err == nil {
					if subPage, err := client.Files(r.Context(), f.FID, 0); err == nil {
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
		SourceCID   string              `json:"source_cid"`
		OutputCID   string              `json:"output_cid"`
		Canary      bool                `json:"canary"`
		CanaryLimit int                 `json:"canary_limit"`
		Items       []WorkbenchPlanItem `json:"items"`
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

	// Step 1: Resolve destination folder CIDs (supporting TargetSubdir even when outputRoot is empty) & group moves.
	type moveGroupKey struct{ srcCID, destCID string }
	moveGroups := make(map[moveGroupKey][]WorkbenchPlanItem)
	renameOnly := make([]WorkbenchPlanItem, 0)

	for _, it := range toRun {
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
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	req.Pickcode = strings.TrimSpace(req.Pickcode)
	req.OutputCID = strings.TrimSpace(req.OutputCID)
	if req.Pickcode == "" || req.OutputCID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pickcode 和 output_cid 不能为空"})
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

	// Build password attempts: explicit password first, else empty + up to 3 saved passwords.
	attempts := []string{req.Password}
	if req.Password == "" {
		unpackCfg := s.loadUnpackConfig(r.Context())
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
		if st != "password" {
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

	// Backoff wait for 115 server-side manifest indexing: 2s -> 4s -> 8s.
	for _, wait := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
		if st == "success" {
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
		if st == "password" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "压缩包需要密码或密码错误", "status": st})
			return
		}
		if st == "failed" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "115 云端解压预处理失败", "status": st})
			return
		}
	}

	if st != "success" {
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{"error": "115 云端准备解压超时，请稍后重试", "status": st})
		return
	}

	unpackCfg := s.loadUnpackConfig(r.Context())
	targetCID := req.OutputCID
	if targetCID == "" || targetCID == "0" {
		if strings.TrimSpace(unpackCfg.ExtractOutputCID) != "" {
			targetCID = strings.TrimSpace(unpackCfg.ExtractOutputCID)
		}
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
	_, _ = s.store.CreateTask(r.Context(), storage.Task{
		Kind:      "extract",
		SourceURI: req.Pickcode,
		Identity:  extractID,
		Title:     fmt.Sprintf("云端解压（%s）", req.Pickcode),
		Status:    "running",
		Stage:     "extract_poll",
		Detail:    detailMsg,
		TargetCID: targetCID,
	})
	s.store.AppendLog(r.Context(), "extract", "info", fmt.Sprintf("已提交 115 云端解压任务（extract_id=%s）", extractID))
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交 115 云端解压任务，后台自动追踪进度"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "extract_id": extractID})
}
