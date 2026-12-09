package api

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/plan"
)

type SnapshotRawEntry struct {
	FID         string               `json:"fid"`
	ParentCID   string               `json:"parent_cid"`
	IsDir       bool                 `json:"is_dir"`
	Name        string               `json:"name"`
	OrigPath    string               `json:"orig_path"`
	Size        int64                `json:"size"`
	SHA1        string               `json:"sha1,omitempty"`
	Pickcode    string               `json:"pickcode,omitempty"`
	SubEntries   []archive.BundleEntry `json:"sub_entries,omitempty"`
	SiblingNames []string              `json:"sibling_names,omitempty"`
	EmptyDir     bool                  `json:"empty_dir,omitempty"`
}

type SnapshotDirNode struct {
	CID       string `json:"cid"`
	ParentCID string `json:"parent_cid"`
	Name      string `json:"name"`
	Depth     int    `json:"depth"`
	Protected bool   `json:"protected,omitempty"`
}

type WorkbenchSnapshot struct {
	SourceCID string                     `json:"source_cid"`
	CreatedAt int64                      `json:"created_at"`
	Entries   []SnapshotRawEntry         `json:"entries"`
	DirNodes  map[string]SnapshotDirNode `json:"dir_nodes,omitempty"`
}

type UndoRunRecord struct {
	ID         string          `json:"id"`
	CreatedAt  int64           `json:"created_at"`
	Summary    string          `json:"summary"`
	RootCID    string          `json:"root_cid"`
	Count      int             `json:"count"`
	RolledBack bool            `json:"rolled_back,omitempty"`
	Items      []plan.PlanItem `json:"items,omitempty"`
}

const (
	writeWaveThreshold = 1500
	writeWaveSleep     = 30 * time.Second
)

type writeWaveLimiter struct {
	processed int
	nextWave  int
}

func newWriteWaveLimiter() *writeWaveLimiter {
	return &writeWaveLimiter{nextWave: writeWaveThreshold}
}

func (wl *writeWaveLimiter) AfterBatch(ctx context.Context, count int, onSleep func(total int)) {
	if count <= 0 {
		return
	}
	wl.processed += count
	if wl.processed < wl.nextWave {
		return
	}
	for wl.processed >= wl.nextWave {
		wl.nextWave += writeWaveThreshold
	}
	if onSleep != nil {
		onSleep(wl.processed)
	}
	timer := time.NewTimer(writeWaveSleep)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

type OutputSHA1Index struct {
	OutputRootCID string            `json:"output_root_cid"`
	UpdatedAt     int64             `json:"updated_at"`
	Entries       map[string]string `json:"entries"` // lowercase sha1 -> relPath
}

func (s *Server) loadOutputSHA1Index(ctx context.Context) OutputSHA1Index {
	idx := OutputSHA1Index{Entries: map[string]string{}}
	_, _ = s.store.GetJSON(ctx, "output_sha1_index", &idx)
	if idx.Entries == nil {
		idx.Entries = map[string]string{}
	}
	return idx
}

func (s *Server) upsertOutputSHA1Index(ctx context.Context, rootCID string, entries map[string]string) {
	if len(entries) == 0 {
		return
	}
	idx := s.loadOutputSHA1Index(ctx)
	if strings.TrimSpace(rootCID) != "" && idx.OutputRootCID == "" {
		idx.OutputRootCID = strings.TrimSpace(rootCID)
	}
	for k, v := range entries {
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" {
			idx.Entries[k] = v
		}
	}
	idx.UpdatedAt = time.Now().Unix()
	_ = s.store.SetJSON(ctx, "output_sha1_index", idx)
}

func (s *Server) handleGetOutputIndexStats(w http.ResponseWriter, r *http.Request) {
	idx := s.loadOutputSHA1Index(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"output_root_cid": idx.OutputRootCID,
		"indexed_count":   len(idx.Entries),
		"updated_at":      idx.UpdatedAt,
	})
}

// handleSyncOutputIndex performs a bounded scan of the archive classification library to build the SHA1 dedup index.
func (s *Server) handleSyncOutputIndex(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}
	rulesCfg, err := s.store.LoadRules(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	rootCID := strings.TrimSpace(rulesCfg.DefaultOutputRootCID)
	if rootCID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请先选择并保存「默认归档分类库 CID」"})
		return
	}

	entries := make(map[string]string, 256)
	scanned := 0
	const maxFiles = 5000
	const maxPages = 6

	// Use flat recursive listing (up to 1150 files/page -> 5000 files in ~5 calls instead of hundreds of BFS calls).
	offset := 0
	for pageNum := 0; pageNum < maxPages && scanned < maxFiles; pageNum++ {
		if r.Context().Err() != nil {
			break
		}
		if err := s.gateway.Acquire(r.Context(), p115.P2Background); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		page, err := client.FilesRecursive(r.Context(), rootCID, offset)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "扫描归档分类库失败：" + err.Error()})
			return
		}
		for _, f := range page.Files {
			if f.IsDir {
				continue
			}
			scanned++
			if sh := strings.ToLower(strings.TrimSpace(f.SHA1)); sh != "" {
				entries[sh] = f.Name
			}
			if scanned >= maxFiles {
				break
			}
		}
		if page.NextOffset == nil || *page.NextOffset <= offset {
			break
		}
		offset = *page.NextOffset
	}

	idx := OutputSHA1Index{
		OutputRootCID: rootCID,
		UpdatedAt:     time.Now().Unix(),
		Entries:       entries,
	}
	_ = s.store.SetJSON(r.Context(), "output_sha1_index", idx)
	msg := fmt.Sprintf("归档分类库指纹索引同步完成：扫描 %d 个文件，收录 %d 条 SHA1", scanned, len(entries))
	s.store.AppendLog(r.Context(), "archive", "info", msg)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"output_root_cid": rootCID,
		"scanned_files":   scanned,
		"indexed_count":   len(entries),
		"updated_at":      idx.UpdatedAt,
	})
}

func collectSnapshotAncestorCIDs(snap WorkbenchSnapshot, ent SnapshotRawEntry) []string {
	out := make([]string, 0, 6)
	seen := make(map[string]bool, 6)
	add := func(cid string) {
		c := strings.TrimSpace(cid)
		if c == "" || c == "0" || seen[c] {
			return
		}
		seen[c] = true
		out = append(out, c)
	}
	if ent.IsDir {
		add(ent.FID)
	}
	cur := strings.TrimSpace(ent.ParentCID)
	for depth := 0; depth < 16 && cur != "" && cur != "0"; depth++ {
		if seen[cur] {
			break
		}
		seen[cur] = true
		out = append(out, cur)
		node, ok := snap.DirNodes[cur]
		if !ok {
			break
		}
		cur = strings.TrimSpace(node.ParentCID)
	}
	add(snap.SourceCID)
	return out
}

func (s *Server) computeItemsFromSnapshot(ctx context.Context, snap WorkbenchSnapshot) ([]WorkbenchPlanItem, error) {
	rulesCfg, err := s.store.LoadRules(ctx)
	if err != nil {
		return nil, err
	}
	unpackCfg := s.loadUnpackConfig(ctx)
	junkSHA1 := map[string]string{}
	_, _ = s.store.GetJSON(ctx, "junk_sha1_blacklist", &junkSHA1)
	outIdx := s.loadOutputSHA1Index(ctx)

	lockedCIDs := map[string]bool{}
	if activeTasks, aerr := s.store.ListActiveOfflineTasks(ctx); aerr == nil {
		for _, at := range activeTasks {
			if tc := strings.TrimSpace(at.TargetCID); tc != "" {
				lockedCIDs[tc] = true
			}
		}
	}

	seenBatchSHA1 := map[string]string{}
	items := make([]WorkbenchPlanItem, 0, len(snap.Entries))

	for _, ent := range snap.Entries {
		ancestorCIDs := collectSnapshotAncestorCIDs(snap, ent)
		cleanOpts := rulesCfg.CleanOptions
		if !archive.ExtractDate(ent.Name).HasYear() {
			if overrideYr := rulesCfg.MatchFolderYearOverrideWithCIDs(ent.OrigPath, ancestorCIDs); overrideYr >= 1990 && overrideYr <= 2099 {
				cleanOpts.ForcedYear = overrideYr
			}
		}
		cleanName := archive.CleanNameWithOptions(ent.Name, ent.IsDir, "", rulesCfg.StripPrefixes, cleanOpts)
		if cleanName == "" {
			cleanName = ent.Name
		}
		cleanName = archive.SafeTruncateFilename(cleanName, archive.DefaultMaxFilenameBytes)
		catName, targetSub, actType, revReq := matchCategoryWithCIDs(ent.Name, ent.OrigPath, ent.SHA1, ent.Size, ent.IsDir, rulesCfg, junkSHA1, ancestorCIDs)
		reason := ""
		if ent.IsDir && ent.EmptyDir {
			catName = archive.CatCleanup
			targetSub = archive.CatCleanup + "/空文件夹"
			actType = "trash"
			revReq = false
			reason = "空文件夹（执行清理后移入 115 回收站）"
		}

		// Cross-library & intra-batch SHA1 deduplication (zero extra 115 API calls!)
		if !ent.IsDir && actType != "trash" {
			if sh := strings.ToLower(strings.TrimSpace(ent.SHA1)); sh != "" {
				if existingPath, dupOut := outIdx.Entries[sh]; dupOut {
					catName = archive.CatDelete
					targetSub = archive.CatDelete + "/重复文件"
					actType = "delete"
					revReq = false
					reason = "SHA1 已存在于归档分类库：" + existingPath
				} else if firstOrig, dupBatch := seenBatchSHA1[sh]; dupBatch {
					catName = archive.CatDelete
					targetSub = archive.CatDelete + "/重复文件"
					actType = "delete"
					revReq = false
					reason = "同批次 SHA1 重复（保留：" + firstOrig + "）"
				} else {
					seenBatchSHA1[sh] = ent.Name
				}
			}
		}

		isLocked := lockedCIDs[ent.ParentCID] || (ent.IsDir && lockedCIDs[ent.FID])
		item := WorkbenchPlanItem{
			FID:            ent.FID,
			CID:            ent.FID,
			SourceCID:      ent.ParentCID,
			IsDir:          ent.IsDir,
			OriginalPath:   ent.OrigPath,
			OriginalName:   ent.Name,
			ProposedName:   cleanName,
			Size:           ent.Size,
			SHA1:           ent.SHA1,
			Pickcode:       ent.Pickcode,
			ActionType:     actType,
			Category:       catName,
			TargetSubdir:   targetSub,
			Reason:         reason,
			ReviewRequired: revReq,
			Locked:         isLocked,
			Selected:       !isLocked,
		}

		if ent.IsDir {
			if len(ent.SubEntries) > 0 {
				plan := archive.ClassifyBundle(ent.SubEntries, archive.ClassifyOptions{SplitPhotoSet: rulesCfg.SplitPhotoSet || unpackCfg.SplitPhotoSet})
				item.BundleKind = plan.Kind
				item.Atomic = plan.Atomic
				if item.Reason == "" {
					item.Reason = plan.Reason
				}
			} else {
				item.BundleKind = archive.BundleMixed
				item.Atomic = true
			}
		} else {
			plan := archive.ClassifyBundle([]archive.BundleEntry{{RelPath: ent.Name, Size: ent.Size, IsDir: false}}, archive.ClassifyOptions{SplitPhotoSet: rulesCfg.SplitPhotoSet || unpackCfg.SplitPhotoSet})
			item.BundleKind = plan.Kind
			item.Atomic = plan.Atomic
			if item.Reason == "" {
				item.Reason = plan.Reason
			}
			if plan.Kind == archive.BundleArchive {
				isSplit, missingReason := checkCloudSplitVolume(ent.Name, ent.SiblingNames)
				dec := extract.DecideRoute(extract.RouteInput{
					Filename:            ent.Name,
					SizeBytes:           ent.Size,
					IsSplitVolume:       isSplit,
					MissingVolumeReason: missingReason,
					PasswordCandidates:  len(unpackCfg.Passwords),
				})
				item.ExtractRoute = dec.Route
				item.Reason = dec.Reason
				if missingReason != "" {
					item.Selected = false
				}
			}
		}

		if isLocked {
			item.Reason = "该目录有活跃离线/解压任务，已自动锁定防误搬"
		}
		items = append(items, item)
	}
	groupLooseSeriesItems(items, rulesCfg.StripPrefixes)
	return items, nil
}

func (s *Server) handleGetWorkbenchSnapshot(w http.ResponseWriter, r *http.Request) {
	var snap WorkbenchSnapshot
	ok, _ := s.store.GetJSON(r.Context(), "workbench_last_snapshot", &snap)
	if !ok || len(snap.Entries) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "has_snapshot": false, "items": []WorkbenchPlanItem{}})
		return
	}
	items, err := s.computeItemsFromSnapshot(r.Context(), snap)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"has_snapshot": true,
		"source_cid":   snap.SourceCID,
		"created_at":   snap.CreatedAt,
		"items":        items,
	})
}

func (s *Server) handleRecomputeWorkbench(w http.ResponseWriter, r *http.Request) {
	var snap WorkbenchSnapshot
	ok, _ := s.store.GetJSON(r.Context(), "workbench_last_snapshot", &snap)
	if !ok || len(snap.Entries) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "暂无已保存的扫描快照，请先点击「扫描预览」"})
		return
	}
	items, err := s.computeItemsFromSnapshot(r.Context(), snap)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("零请求重算完成：基于本地快照重新匹配 %d 项", len(items)))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"source_cid": snap.SourceCID,
		"created_at": snap.CreatedAt,
		"items":      items,
	})
}

func (s *Server) appendUndoRun(ctx context.Context, runID, rootCID, summary string, items []plan.PlanItem) string {
	if len(items) == 0 {
		return ""
	}
	runID = strings.TrimSpace(runID)
	var runs []UndoRunRecord
	_, _ = s.store.GetJSON(ctx, "workbench_undo_runs", &runs)
	if runID != "" {
		for i := range runs {
			if runs[i].ID == runID && !runs[i].RolledBack {
				runs[i].Items = append(runs[i].Items, items...)
				runs[i].Count = len(runs[i].Items)
				runs[i].CreatedAt = time.Now().Unix()
				runs[i].Summary = fmt.Sprintf("整理撤回（共 %d 项，%s）", runs[i].Count, time.Now().Format("01-02 15:04"))
				_ = s.store.SetJSON(ctx, "workbench_undo_runs", runs)
				return runID
			}
		}
	} else {
		runID = fmt.Sprintf("undo_%d", time.Now().UnixNano())
	}
	rec := UndoRunRecord{
		ID:        runID,
		CreatedAt: time.Now().Unix(),
		Summary:   summary,
		RootCID:   rootCID,
		Count:     len(items),
		Items:     items,
	}
	runs = append([]UndoRunRecord{rec}, runs...)
	if len(runs) > 10 {
		runs = runs[:10]
	}
	_ = s.store.SetJSON(ctx, "workbench_undo_runs", runs)
	return runID
}

func (s *Server) handleListUndoRuns(w http.ResponseWriter, r *http.Request) {
	var runs []UndoRunRecord
	_, _ = s.store.GetJSON(r.Context(), "workbench_undo_runs", &runs)
	out := make([]UndoRunRecord, 0, len(runs))
	for _, run := range runs {
		run.Items = nil
		out = append(out, run)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleRollbackUndoRun(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}
	if !s.workbenchExecMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前已有归档或回滚任务在执行中"})
		return
	}
	defer s.workbenchExecMu.Unlock()

	var runs []UndoRunRecord
	_, _ = s.store.GetJSON(r.Context(), "workbench_undo_runs", &runs)
	idx := -1
	for i := range runs {
		if runs[i].ID == runID {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "未找到该撤回记录"})
		return
	}
	target := runs[idx]
	if target.RolledBack {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "该批次已经执行过撤回"})
		return
	}

	restored := 0
	failed := 0
	var errs []string
	folderCache := map[string]string{}

	// Group rollback moves & renames in batches of <=50 to prevent 115 write-rate bursts.
	type moveKey struct{ src, dst string }
	moveGroups := map[moveKey][]string{}
	moveOrder := []moveKey{}
	renameGroups := map[string]map[string]string{}
	renameOrder := []string{}
	fatalStop := false

	for i := len(target.Items) - 1; i >= 0 && !fatalStop; i-- {
		it := target.Items[i]
		if strings.TrimSpace(it.FID) == "" || strings.TrimSpace(it.ParentCID) == "" {
			continue
		}
		destCID := target.RootCID
		if destCID == "" {
			destCID = it.ParentCID
		}
		if sub := strings.Trim(it.TargetDir, "/"); sub != "" && destCID != "" {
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
				if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
					errs = append(errs, err.Error())
					destCID = ""
					fatalStop = true
					break
				}
				nextCID, err := client.EnsureFolder(r.Context(), destCID, seg)
				if err != nil {
					errs = append(errs, it.TargetName+": 创建还原目录失败 "+err.Error())
					destCID = ""
					if p115.IsFatalRiskError(err) {
						fatalStop = true
					}
					break
				}
				folderCache[ck] = nextCID
				destCID = nextCID
			}
		}
		if destCID == "" {
			failed++
			continue
		}
		if destCID != it.ParentCID {
			mk := moveKey{src: it.ParentCID, dst: destCID}
			if _, exists := moveGroups[mk]; !exists {
				moveOrder = append(moveOrder, mk)
			}
			moveGroups[mk] = append(moveGroups[mk], it.FID)
		}
		curBase := path.Base(strings.Trim(strings.ReplaceAll(strings.TrimSpace(it.OriginalPath), "\\", "/"), "/"))
		if tn := strings.TrimSpace(it.TargetName); tn != "" && tn != curBase {
			if _, exists := renameGroups[destCID]; !exists {
				renameGroups[destCID] = map[string]string{}
				renameOrder = append(renameOrder, destCID)
			}
			renameGroups[destCID][it.FID] = tn
		}
	}

	needsMove := map[string]bool{}
	for _, fids := range moveGroups {
		for _, id := range fids {
			needsMove[id] = true
		}
	}
	sleepCtx := func(d time.Duration) bool {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return false
		case <-timer.C:
			return true
		}
	}

	const rbChunk = 50
	wave := newWriteWaveLimiter()
	movedOK := map[string]bool{}
	for _, mk := range moveOrder {
		if fatalStop {
			break
		}
		fids := moveGroups[mk]
		for start := 0; start < len(fids); start += rbChunk {
			end := min(start+rbChunk, len(fids))
			chunk := fids[start:end]
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				failed += len(chunk)
				errs = append(errs, err.Error())
				fatalStop = true
				break
			}
			if err := client.BatchMove(r.Context(), mk.src, chunk, mk.dst); err != nil {
				failed += len(chunk)
				errs = append(errs, "批量移动还原失败: "+err.Error())
				if p115.IsFatalRiskError(err) {
					fatalStop = true
					break
				}
				continue
			}
			for _, id := range chunk {
				movedOK[id] = true
			}
			restored += len(chunk)
			wave.AfterBatch(r.Context(), len(chunk), func(total int) {
				s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("防风控波次休眠：撤回已连续处理 %d 项，休眠 30 秒", total))
			})
			if end < len(fids) && !sleepCtx(2500*time.Millisecond) {
				fatalStop = true
				break
			}
		}
	}

	for _, dCID := range renameOrder {
		if fatalStop {
			break
		}
		batch := map[string]string{}
		flushRename := func() bool {
			if len(batch) == 0 {
				return true
			}
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				failed += len(batch)
				errs = append(errs, err.Error())
				fatalStop = true
				return false
			}
			if err := client.BatchRename(r.Context(), dCID, batch); err != nil {
				failed += len(batch)
				errs = append(errs, "批量改名还原失败: "+err.Error())
				if p115.IsFatalRiskError(err) {
					fatalStop = true
					return false
				}
			} else {
				for id := range batch {
					if !needsMove[id] {
						restored++
					}
				}
			}
			batch = map[string]string{}
			return true
		}
		for fid, tn := range renameGroups[dCID] {
			// Never rename an item whose rollback move failed (it is still in its previous folder).
			if needsMove[fid] && !movedOK[fid] {
				continue
			}
			batch[fid] = tn
			if len(batch) >= rbChunk {
				if !flushRename() {
					break
				}
				if !sleepCtx(2500 * time.Millisecond) {
					fatalStop = true
					break
				}
			}
		}
		if !fatalStop {
			_ = flushRename()
		}
	}

	runs[idx].RolledBack = failed == 0
	_ = s.store.SetJSON(r.Context(), "workbench_undo_runs", runs)
	msg := fmt.Sprintf("服务端一键撤回完成：还原 %d 项，失败 %d 项", restored, failed)
	s.store.AppendLog(r.Context(), "workbench", "info", msg)
	s.bus.Publish(events.Event{Type: "workbench_done", Topic: "workbench", Message: msg})
	writeJSON(w, http.StatusOK, map[string]any{"ok": failed == 0, "restored": restored, "failed": failed, "errors": errs})
}

// groupLooseSeriesItems detects loose (non-dir) media files sharing the same normalized series base name
// (>= 2 files in the same parent & target category) and places them into a dedicated subfolder named after that series.
func groupLooseSeriesItems(items []WorkbenchPlanItem, stripPrefixes []string) {
	type grpKey struct {
		parentCID string
		targetSub string
		seriesKey string
	}
	type grpBucket struct {
		folderName string
		indices    []int
	}
	groups := make(map[grpKey]*grpBucket)
	for i := range items {
		it := &items[i]
		if it.IsDir || it.Locked || it.ActionType != "move" || it.BundleKind == archive.BundleArchive {
			continue
		}
		sk, folderName := archive.ExtractSeriesKey(it.OriginalName, stripPrefixes)
		if sk == "" || folderName == "" {
			continue
		}
		k := grpKey{
			parentCID: it.SourceCID,
			targetSub: strings.Trim(it.TargetSubdir, "/"),
			seriesKey: sk,
		}
		b, ok := groups[k]
		if !ok {
			b = &grpBucket{folderName: folderName}
			groups[k] = b
		}
		b.indices = append(b.indices, i)
	}
	for _, b := range groups {
		if len(b.indices) < 2 {
			continue
		}
		for _, idx := range b.indices {
			it := &items[idx]
			cur := strings.Trim(it.TargetSubdir, "/")
			// Avoid duplicating folder segment if targetSub already ends with the same name.
			lastSeg := cur
			if slash := strings.LastIndex(cur, "/"); slash >= 0 {
				lastSeg = cur[slash+1:]
			}
			if !strings.EqualFold(lastSeg, b.folderName) {
				if cur == "" {
					it.TargetSubdir = b.folderName
				} else {
					it.TargetSubdir = cur + "/" + b.folderName
				}
			}
			note := fmt.Sprintf("同名散装自动归拢（共 %d 项）", len(b.indices))
			if it.Reason == "" {
				it.Reason = note
			} else if !strings.Contains(it.Reason, "同名散装自动归拢") {
				it.Reason = it.Reason + " · " + note
			}
		}
	}
}
