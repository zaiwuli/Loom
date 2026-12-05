package archive

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ActiveLockInfo describes active Ark pipeline targets/paths that must be protected.
type ActiveLockInfo struct {
	LockedCIDs  map[string]bool
	LockedPaths []string
}

type PlanComputeOptions struct {
	OutputRootCID string
	RecentDays    int
	OutputSHA1Map map[string]string
	Now           time.Time
}

var reDateShellSeg = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ComputePlan runs the built-in rule engine against a persisted snapshot.
// It is pure and deterministic so recompute requires zero 115 API calls.
func ComputePlan(planID string, rootCID string, snap *SnapshotExport, cfg RuleConfig, junkSHA1 map[string]bool, locks ActiveLockInfo) []PlanItem {
	return ComputePlanWithOptions(planID, rootCID, snap, cfg, junkSHA1, locks, PlanComputeOptions{})
}

func ComputePlanWithOptions(planID string, rootCID string, snap *SnapshotExport, cfg RuleConfig, junkSHA1 map[string]bool, locks ActiveLockInfo, opts PlanComputeOptions) []PlanItem {
	if snap == nil || len(snap.Files) == 0 {
		return nil
	}
	cfg.Normalize()
	planVideoExts := cfg.EffectiveVideoExts()
	planImageExts := cfg.EffectiveImageExts()
	planArchiveExts := cfg.EffectiveArchiveExts()
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	todayStr := now.Format("2006-01-02")
	cutoffStr := ""
	if opts.RecentDays > 0 {
		cutoffStr = now.AddDate(0, 0, -opts.RecentDays).Format("2006-01-02")
	}

	// Filter snapshot files by recent_days if enabled, and record direct date-shell CIDs.
	filteredFiles := make([]SnapshotExportFile, 0, len(snap.Files))
	dateShellCIDs := make(map[string]string)
	for _, f := range snap.Files {
		rel := normalizeRel(f.RelPath)
		if rel == "" {
			rel = f.Name
		}
		if cutoffStr != "" {
			dateSeg := extractDateShellFromRel(rel)
			if dateSeg == "" || dateSeg < cutoffStr {
				continue
			}
		}
		filteredFiles = append(filteredFiles, f)
		dir := path.Dir(rel)
		if dir != "." && dir != "/" && dir != "" && reDateShellSeg.MatchString(path.Base(dir)) && f.CID != "" && f.CID != rootCID {
			dateShellCIDs[dir] = f.CID
		}
	}
	if len(filteredFiles) == 0 {
		return nil
	}

	// Sort enabled categories by priority (ascending).
	var activeCats []CategoryRule
	for _, c := range cfg.Categories {
		if c.Enabled {
			activeCats = append(activeCats, c)
		}
	}
	sort.SliceStable(activeCats, func(i, j int) bool {
		return activeCats[i].Priority < activeCats[j].Priority
	})

	var dateCatName, dateCatTarget = CatHotel, CatHotel
	var deleteCatName, deleteCatTarget = CatDelete, CatDelete
	for _, c := range activeCats {
		switch c.Mode {
		case "date_tree":
			if dateCatName == CatHotel {
				dateCatName, dateCatTarget = c.Name, c.TargetPath
			}
		case "quarantine":
			deleteCatName, deleteCatTarget = c.Name, c.TargetPath
		}
	}

	adExtSet := make(map[string]bool, len(cfg.AdExts))
	for _, e := range cfg.AdExts {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" {
			if !strings.HasPrefix(e, ".") {
				e = "." + e
			}
			adExtSet[e] = true
		}
	}

	// Group files by immediate parent directory relative path.
	type dirGroup struct {
		dirPath string
		dirCID  string
		files   []SnapshotExportFile
	}
	groupsMap := make(map[string]*dirGroup)
	var groupOrder []string

	for _, f := range filteredFiles {
		rel := normalizeRel(f.RelPath)
		if rel == "" {
			rel = f.Name
		}
		dir := path.Dir(rel)
		if dir == "." || dir == "/" {
			dir = ""
		}
		g, ok := groupsMap[dir]
		if !ok {
			g = &dirGroup{dirPath: dir, dirCID: f.CID}
			groupsMap[dir] = g
			groupOrder = append(groupOrder, dir)
		}
		g.files = append(g.files, f)
	}
	sort.Strings(groupOrder)

	var items []PlanItem
	seenFileSHA1 := make(map[string]string)   // sha1 -> kept src_path
	seenFolderSHA1 := make(map[string]string) // multiset signature -> kept dirPath
	seq := 0
	nextID := func() string {
		seq++
		return fmt.Sprintf("%s_i%05d", planID, seq)
	}

	// Track batch keys among undated loose files for undated_batch clustering.
	batchCounts := make(map[string]int)
	for _, dir := range groupOrder {
		g := groupsMap[dir]
		if dir == "" || len(g.files) == 1 {
			for _, f := range g.files {
				stem := strings.TrimSuffix(f.Name, filepath.Ext(f.Name))
				if bk := extractBatchKey(stem); bk != "" {
					batchCounts[bk]++
				}
			}
		}
	}

	// Helper to classify a single file (used for root-level files or promoted single-video shell files).
	classifyLooseFile := func(f SnapshotExportFile, overrideShellName string, shellDirPath string, shellCID string) {
		rel := normalizeRel(f.RelPath)
		if rel == "" {
			rel = f.Name
		}
		ext := strings.ToLower(filepath.Ext(f.Name))
		stem := strings.TrimSuffix(f.Name, filepath.Ext(f.Name))
		locked := isLocked(f.FID, f.CID, rel, locks)

		// 1. Confirmed junk -> 待清理 (trash)
		if reason, isJunk := matchJunk(f, ext, cfg, junkSHA1, adExtSet, planVideoExts); isJunk {
			items = append(items, makeTrashItem(nextID(), planID, f, rel, reason, locked))
			return
		}

		// Determine effective name for classification & cleaning.
		rawForName := f.Name
		if overrideShellName != "" && isMeaninglessName(stem) {
			rawForName = overrideShellName + ext
		}
		dt := ExtractDate(rawForName)
		if !dt.HasYear() && overrideShellName != "" {
			if sdt := ExtractDate(overrideShellName); sdt.HasYear() {
				dt = sdt
			}
		}
		cleanOpts := cfg.CleanOptions
		if forcedYear := cfg.MatchFolderYearOverride(rel); forcedYear > 0 {
			dt.Year = forcedYear
			cleanOpts.ForcedYear = forcedYear
		}

		// 2. Pre-2020 -> 待删除/2020年前旧资源/
		if dt.HasYear() && dt.Year < cfg.DeleteBeforeYear {
			cleaned := CleanNameWithOptions(rawForName, false, dt.PrefixString(), cfg.StripPrefixes, cleanOpts)
			dst := path.Join(deleteCatTarget, fmt.Sprintf("%d年前旧资源", cfg.DeleteBeforeYear), cleaned)
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: "delete", ExecPhase: 1,
				Category: deleteCatName, SubBucket: fmt.Sprintf("%d年前旧资源", cfg.DeleteBeforeYear),
				SrcPath: rel, DstPath: dst, SuggestedDstPath: dst,
				FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
				Confidence: "high", ReviewRequired: false,
				DecisionStatus: lockedOr(locked, "auto_ready"),
				Rollbackable:   true, ArkLocked: locked,
				RuleReason: fmt.Sprintf("年份 %d < %d，直入待删除", dt.Year, cfg.DeleteBeforeYear),
			})
			return
		}

		// 2b. Cross-root output SHA1 duplicate -> 待删除/重复文件/
		if opts.OutputRootCID != "" && opts.OutputRootCID != rootCID && f.SHA1 != "" && len(opts.OutputSHA1Map) > 0 {
			if existingDst, hit := opts.OutputSHA1Map[strings.ToLower(f.SHA1)]; hit {
				cleaned := CleanNameWithOptions(rawForName, false, dt.PrefixString(), cfg.StripPrefixes, cleanOpts)
				dst := path.Join(deleteCatTarget, "重复文件", cleaned)
				items = append(items, PlanItem{
					ID: nextID(), PlanID: planID, ActionType: "delete", ExecPhase: 1,
					Category: deleteCatName, SubBucket: "重复文件",
					SrcPath: rel, DstPath: dst, SuggestedDstPath: dst,
					FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
					Confidence: "high", ReviewRequired: false,
					DecisionStatus: lockedOr(locked, "auto_ready"),
					Rollbackable:   true, ArkLocked: locked,
					RuleReason: fmt.Sprintf("SHA1 已存在于成品库：%s", existingDst), GroupKey: "dup_output_" + strings.ToLower(f.SHA1),
				})
				return
			}
		}

		// 2c. In-plan SHA1 duplicate -> 待删除/重复文件/
		if f.SHA1 != "" {
			if kept, exists := seenFileSHA1[strings.ToLower(f.SHA1)]; exists {
				cleaned := CleanNameWithOptions(rawForName, false, dt.PrefixString(), cfg.StripPrefixes, cleanOpts)
				dst := path.Join(deleteCatTarget, "重复文件", cleaned)
				items = append(items, PlanItem{
					ID: nextID(), PlanID: planID, ActionType: "delete", ExecPhase: 1,
					Category: deleteCatName, SubBucket: "重复文件",
					SrcPath: rel, DstPath: dst, SuggestedDstPath: dst,
					FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
					Confidence: "high", ReviewRequired: false,
					DecisionStatus: lockedOr(locked, "auto_ready"),
					Rollbackable:   true, ArkLocked: locked,
					RuleReason: fmt.Sprintf("SHA1 与 %s 重复", kept), GroupKey: "dup_" + f.SHA1,
				})
				return
			}
			seenFileSHA1[strings.ToLower(f.SHA1)] = rel
		}

		// 3 & 4. Dynamic categories by priority (custom keyword/ext, keyword_sub, archive)
		if cat, sub, matched := matchDynamicCategory(rawForName, ext, activeCats, planArchiveExts); matched {
			cleaned := CleanNameWithOptions(rawForName, false, dt.PrefixString(), cfg.StripPrefixes, cleanOpts)
			dst := buildDynamicDst(cat, sub, cleaned, dt)
			act, phase, rb := resolveActionForItem(cat.DefaultAction, false)
			if act == "trash" {
				dst = ""
			}
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: act, ExecPhase: phase,
				Category: cat.Name, SubBucket: sub,
				SrcPath: rel, DstPath: dst, SuggestedDstPath: dst,
				FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
				Confidence: "high", ReviewRequired: false,
				DecisionStatus: lockedOr(locked, "auto_ready"),
				Rollbackable:   rb, ArkLocked: locked,
				RuleReason: fmt.Sprintf("命中分类规则：%s", cat.Name),
			})
			return
		}

		// 5. Hotel video/image by date
		if dt.HasYear() && dt.HasMonth() {
			cleaned := CleanNameWithOptions(rawForName, false, dt.PrefixString(), cfg.StripPrefixes, cleanOpts)
			dst := path.Join(dateCatTarget, fmt.Sprintf("%04d年", dt.Year), dt.YearMonth(), cleaned)
			reason := "酒店偷拍按年月归档"
			if overrideShellName != "" {
				reason = "单视频独立外壳拆壳提级并规范命名"
			}
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: "file_move", ExecPhase: 3,
				Category: dateCatName, SubBucket: dt.YearMonth(),
				SrcPath: rel, DstPath: dst, SuggestedDstPath: dst,
				FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
				Confidence: "high", ReviewRequired: false,
				DecisionStatus: lockedOr(locked, "auto_ready"),
				Rollbackable:   true, ArkLocked: locked,
				RuleReason: reason,
			})
			return
		}
		if dt.HasYear() {
			cleaned := CleanNameWithOptions(rawForName, false, dt.PrefixString(), cfg.StripPrefixes, cleanOpts)
			dst := path.Join(dateCatTarget, fmt.Sprintf("%04d年", dt.Year), "未标注月份", cleaned)
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: "file_move", ExecPhase: 3,
				Category: dateCatName, SubBucket: "未标注月份",
				SrcPath: rel, DstPath: dst, SuggestedDstPath: dst,
				FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
				Confidence: "medium", ReviewRequired: true, ReviewReason: "undated_desc",
				DecisionStatus: lockedOr(locked, "pending_review"),
				Rollbackable:   true, ArkLocked: locked,
				RuleReason: "仅有年份无月份，待人工确认",
			})
			return
		}

		// 5b. Undated 3-way split
		cleaned := CleanNameWithOptions(rawForName, false, "", cfg.StripPrefixes, cleanOpts)
		bk := extractBatchKey(stem)
		var sub, revReason, rReason string
		switch {
		case bk != "" && batchCounts[bk] >= 2:
			sub = "未标注日期_批次合集"
			revReason = "undated_batch"
			rReason = fmt.Sprintf("未标注日期但命中批次前缀（%s）", bk)
		case hasChineseText(strings.TrimSuffix(cleaned, ext)) || dt.HasMonth():
			sub = "未标注年份_有文字描述"
			revReason = "undated_desc"
			rReason = "未标注年份但含文字描述或月日信息"
		case isMeaninglessName(stem):
			sub = "纯序号无批次"
			revReason = "undated_seq"
			rReason = "纯序号/无意义短名且无法成批"
		default:
			sub = "未标注年份_有文字描述"
			revReason = "undated_desc"
			rReason = "未标注年份，待人工确认"
		}
		dst := path.Join(dateCatTarget, "未标注日期", sub, cleaned)
		items = append(items, PlanItem{
			ID: nextID(), PlanID: planID, ActionType: "file_move", ExecPhase: 3,
			Category: dateCatName, SubBucket: sub,
			SrcPath: rel, DstPath: dst, SuggestedDstPath: dst,
			FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
			Confidence: "low", ReviewRequired: true, ReviewReason: revReason,
			DecisionStatus: lockedOr(locked, "pending_review"),
			Rollbackable:   true, ArkLocked: locked,
			RuleReason: rReason, GroupKey: bk,
		})
	}

	// Process each directory group.
	for _, dir := range groupOrder {
		g := groupsMap[dir]
		if dir == "" || reDateShellSeg.MatchString(path.Base(dir)) {
			for _, f := range g.files {
				classifyLooseFile(f, "", "", "")
			}
			continue
		}

		var adFiles, videos, images, others []SnapshotExportFile
		for _, f := range g.files {
			ext := strings.ToLower(filepath.Ext(f.Name))
			if reason, isJunk := matchJunk(f, ext, cfg, junkSHA1, adExtSet, planVideoExts); isJunk {
				_ = reason
				adFiles = append(adFiles, f)
			} else if planVideoExts[ext] {
				videos = append(videos, f)
			} else if planImageExts[ext] {
				images = append(images, f)
			} else {
				others = append(others, f)
			}
		}

		// Emit trash items for any ad files inside the folder.
		for _, af := range adFiles {
			rel := normalizeRel(af.RelPath)
			ext := strings.ToLower(filepath.Ext(af.Name))
			reason, _ := matchJunk(af, ext, cfg, junkSHA1, adExtSet, planVideoExts)
			locked := isLocked(af.FID, af.CID, rel, locks)
			items = append(items, makeTrashItem(nextID(), planID, af, rel, reason, locked))
		}

		// Single-video independent shell folder -> unwrap & promote!
		if len(videos) == 1 && len(images) == 0 && len(others) == 0 {
			shellName := path.Base(dir)
			classifyLooseFile(videos[0], shellName, dir, g.dirCID)
			// Mark empty shell folder itself as trash if it has its own CID != rootCID.
			if g.dirCID != "" && g.dirCID != rootCID {
				locked := isLocked(g.dirCID, "", dir, locks)
				items = append(items, PlanItem{
					ID: nextID(), PlanID: planID, ActionType: "trash", ExecPhase: 0,
					Category: CatCleanup, SubBucket: "拆壳空外壳",
					SrcPath: dir, DstPath: "", SuggestedDstPath: "",
					FID: g.dirCID, SrcCID: rootCID, IsDir: true, ChildCount: len(adFiles),
					Confidence: "high", ReviewRequired: false,
					DecisionStatus: lockedOr(locked, "auto_ready"),
					Rollbackable:   false, ArkLocked: locked,
					RuleReason: "单视频拆壳后残留空外壳，直删回收站",
				})
			}
			continue
		}

		mediaCount := len(videos) + len(images)
		if mediaCount == 0 {
			// Remaining non-media non-ad files -> process individually.
			for _, f := range others {
				classifyLooseFile(f, "", "", "")
			}
			continue
		}

		// Collection folder (mediaCount >= 2 or video+images): keep whole folder (folder_move)!
		folderName := path.Base(dir)
		locked := isLocked(g.dirCID, "", dir, locks)

		// Compute multiset SHA1 signature for duplicate collection check.
		sig := collectionSHA1Signature(append(append([]SnapshotExportFile{}, videos...), images...))
		if sig != "" {
			if keptDir, exists := seenFolderSHA1[sig]; exists {
				cleanedDir := CleanNameWithOptions(folderName, true, "", cfg.StripPrefixes, cfg.CleanOptions)
				dst := path.Join(CatDelete, "重复合集", cleanedDir)
				items = append(items, PlanItem{
					ID: nextID(), PlanID: planID, ActionType: "delete", ExecPhase: 1,
					Category: CatDelete, SubBucket: "重复合集",
					SrcPath: dir, DstPath: dst, SuggestedDstPath: dst,
					FID: g.dirCID, SrcCID: rootCID, IsDir: true, ChildCount: mediaCount,
					Confidence: "high", ReviewRequired: false,
					DecisionStatus: lockedOr(locked, "auto_ready"),
					Rollbackable:   true, ArkLocked: locked,
					RuleReason: fmt.Sprintf("合集媒体 SHA1 集合与 %s 完全一致", keptDir),
					GroupKey:   "dupdir_" + sig,
				})
				continue
			}
			seenFolderSHA1[sig] = dir
		}

		// Determine collection date: folderName > child mode YYYY-MM > child earliest YYYY-MM.
		dt := resolveCollectionDate(folderName, append(append([]SnapshotExportFile{}, videos...), images...))
		dirCleanOpts := cfg.CleanOptions
		if forcedYear := cfg.MatchFolderYearOverride(dir); forcedYear > 0 {
			dt.Year = forcedYear
			dirCleanOpts.ForcedYear = forcedYear
		}

		if dt.HasYear() && dt.Year < cfg.DeleteBeforeYear {
			cleanedDir := CleanNameWithOptions(folderName, true, dt.PrefixString(), cfg.StripPrefixes, dirCleanOpts)
			dst := path.Join(deleteCatTarget, fmt.Sprintf("%d年前旧资源", cfg.DeleteBeforeYear), cleanedDir)
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: "delete", ExecPhase: 1,
				Category: deleteCatName, SubBucket: fmt.Sprintf("%d年前旧资源", cfg.DeleteBeforeYear),
				SrcPath: dir, DstPath: dst, SuggestedDstPath: dst,
				FID: g.dirCID, SrcCID: rootCID, IsDir: true, ChildCount: mediaCount,
				Confidence: "high", ReviewRequired: false,
				DecisionStatus: lockedOr(locked, "auto_ready"),
				Rollbackable:   true, ArkLocked: locked,
				RuleReason: fmt.Sprintf("合集年份 %d < %d，直入待删除", dt.Year, cfg.DeleteBeforeYear),
			})
			continue
		}

		if cat, sub, matched := matchDynamicCategory(folderName, "", activeCats, planArchiveExts); matched {
			cleanedDir := CleanNameWithOptions(folderName, true, dt.PrefixString(), cfg.StripPrefixes, dirCleanOpts)
			dst := buildDynamicDst(cat, sub, cleanedDir, dt)
			act, phase, rb := resolveActionForItem(cat.DefaultAction, true)
			if act == "trash" {
				dst = ""
			}
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: act, ExecPhase: phase,
				Category: cat.Name, SubBucket: sub,
				SrcPath: dir, DstPath: dst, SuggestedDstPath: dst,
				FID: g.dirCID, SrcCID: rootCID, IsDir: true, ChildCount: mediaCount,
				Confidence: "high", ReviewRequired: false,
				DecisionStatus: lockedOr(locked, "auto_ready"),
				Rollbackable:   rb, ArkLocked: locked,
				RuleReason: fmt.Sprintf("合集命中分类规则：%s", cat.Name),
			})
			continue
		}

		if dt.HasYear() && dt.HasMonth() {
			cleanedDir := CleanNameWithOptions(folderName, true, dt.PrefixString(), cfg.StripPrefixes, dirCleanOpts)
			dst := path.Join(dateCatTarget, fmt.Sprintf("%04d年", dt.Year), dt.YearMonth(), cleanedDir)
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: "folder_move", ExecPhase: 2,
				Category: dateCatName, SubBucket: dt.YearMonth(),
				SrcPath: dir, DstPath: dst, SuggestedDstPath: dst,
				FID: g.dirCID, SrcCID: rootCID, IsDir: true, ChildCount: mediaCount,
				Confidence: "high", ReviewRequired: false,
				DecisionStatus: lockedOr(locked, "auto_ready"),
				Rollbackable:   true, ArkLocked: locked,
				RuleReason: fmt.Sprintf("合集整夹归档至 %s（跨月不拆散）", dt.YearMonth()),
			})
			continue
		}

		if dt.HasYear() {
			cleanedDir := CleanNameWithOptions(folderName, true, dt.PrefixString(), cfg.StripPrefixes, dirCleanOpts)
			dst := path.Join(dateCatTarget, fmt.Sprintf("%04d年", dt.Year), "未标注月份", cleanedDir)
			items = append(items, PlanItem{
				ID: nextID(), PlanID: planID, ActionType: "folder_move", ExecPhase: 2,
				Category: dateCatName, SubBucket: "未标注月份",
				SrcPath: dir, DstPath: dst, SuggestedDstPath: dst,
				FID: g.dirCID, SrcCID: rootCID, IsDir: true, ChildCount: mediaCount,
				Confidence: "medium", ReviewRequired: true, ReviewReason: "undated_desc",
				DecisionStatus: lockedOr(locked, "pending_review"),
				Rollbackable:   true, ArkLocked: locked,
				RuleReason: "合集仅有年份无月份，待人工确认",
			})
			continue
		}

		cleanedDir := CleanNameWithOptions(folderName, true, "", cfg.StripPrefixes, dirCleanOpts)
		sub := "未标注日期_批次合集"
		revReason := "undated_batch"
		if hasChineseText(cleanedDir) {
			sub = "未标注年份_有文字描述"
			revReason = "undated_desc"
		}
		dst := path.Join(dateCatTarget, "未标注日期", sub, cleanedDir)
		items = append(items, PlanItem{
			ID: nextID(), PlanID: planID, ActionType: "folder_move", ExecPhase: 2,
			Category: dateCatName, SubBucket: sub,
			SrcPath: dir, DstPath: dst, SuggestedDstPath: dst,
			FID: g.dirCID, SrcCID: rootCID, IsDir: true, ChildCount: mediaCount,
			Confidence: "low", ReviewRequired: true, ReviewReason: revReason,
			DecisionStatus: lockedOr(locked, "pending_review"),
			Rollbackable:   true, ArkLocked: locked,
			RuleReason: "合集未标注日期，待人工确认",
		})
	}

	// Resolve same-destination collisions by appending _1, _2...
	resolveCollisions(items)

	// Phase 4: clean empty old date shells when moving across roots.
	if opts.OutputRootCID != "" && opts.OutputRootCID != rootCID && cfg.ShouldAutoCleanEmptyDateShells() {
		shellDirs := make([]string, 0, len(dateShellCIDs))
		for d := range dateShellCIDs {
			shellDirs = append(shellDirs, d)
		}
		sort.Strings(shellDirs)
		for _, shell := range shellDirs {
			shellDate := path.Base(shell)
			if shellDate >= todayStr {
				continue
			}
			prefix := shell + "/"
			hasChild := false
			allSafe := true
			for _, it := range items {
				if it.SrcPath == shell || strings.HasPrefix(it.SrcPath, prefix) {
					hasChild = true
					if it.ArkLocked || it.ReviewRequired || it.DecisionStatus != "auto_ready" {
						allSafe = false
						break
					}
				}
			}
			if hasChild && allSafe {
				items = append(items, PlanItem{
					ID: nextID(), PlanID: planID, ActionType: "trash", ExecPhase: 4,
					Category: CatCleanup, SubBucket: "搬空旧日期壳",
					SrcPath: shell, DstPath: "", SuggestedDstPath: "",
					FID: dateShellCIDs[shell], SrcCID: rootCID, IsDir: true,
					Confidence: "high", ReviewRequired: false,
					DecisionStatus: "auto_ready", Rollbackable: false,
					RuleReason: "旧日期目录已全部归档至成品库，清理空壳",
				})
			}
		}
	}

	return items
}

func extractDateShellFromRel(rel string) string {
	dir := path.Dir(rel)
	if dir == "." || dir == "/" || dir == "" {
		return ""
	}
	parts := strings.Split(dir, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if reDateShellSeg.MatchString(parts[i]) {
			return parts[i]
		}
	}
	return ""
}

func resolveCollectionDate(folderName string, children []SnapshotExportFile) ExtractedDate {
	fdt := ExtractDate(folderName)
	if fdt.HasYear() && fdt.HasMonth() {
		return fdt
	}

	type ymCount struct {
		ym    string
		dt    ExtractedDate
		count int
	}
	counts := make(map[string]*ymCount)
	var earliest ExtractedDate
	for _, ch := range children {
		cdt := ExtractDate(ch.Name)
		if !cdt.HasYear() {
			continue
		}
		if !earliest.HasYear() || cdt.Year < earliest.Year || (cdt.Year == earliest.Year && cdt.Month < earliest.Month) {
			earliest = cdt
		}
		if ym := cdt.YearMonth(); ym != "" {
			if rec, ok := counts[ym]; ok {
				rec.count++
			} else {
				counts[ym] = &ymCount{ym: ym, dt: cdt, count: 1}
			}
		}
	}

	var best *ymCount
	for _, rec := range counts {
		if best == nil || rec.count > best.count || (rec.count == best.count && rec.ym < best.ym) {
			best = rec
		}
	}
	if best != nil {
		return best.dt
	}
	if fdt.HasYear() {
		return fdt
	}
	return earliest
}

func collectionSHA1Signature(files []SnapshotExportFile) string {
	var sha1s []string
	for _, f := range files {
		if f.SHA1 == "" {
			return ""
		}
		sha1s = append(sha1s, strings.ToLower(f.SHA1))
	}
	if len(sha1s) == 0 {
		return ""
	}
	sort.Strings(sha1s)
	return strings.Join(sha1s, ",")
}

func matchJunk(f SnapshotExportFile, ext string, cfg RuleConfig, junkSHA1 map[string]bool, adExts map[string]bool, videoExtSet map[string]bool) (string, bool) {
	if f.SHA1 != "" && junkSHA1[strings.ToLower(f.SHA1)] {
		return "命中广告 SHA1 黑名单", true
	}
	if adExts[ext] {
		return fmt.Sprintf("命中广告/导航扩展名 %s", ext), true
	}
	sizeMB := float64(f.Size) / (1024 * 1024)
	lowerName := strings.ToLower(f.Name)
	for _, kw := range cfg.AdKeywords {
		kw = strings.TrimSpace(strings.ToLower(kw))
		if kw != "" && strings.Contains(lowerName, kw) && (cfg.AdKeywordMaxMB <= 0 || sizeMB < cfg.AdKeywordMaxMB) {
			return fmt.Sprintf("命中广告关键词「%s」且体积 < %.0fMB", kw, cfg.AdKeywordMaxMB), true
		}
	}
	if videoExtSet[ext] && cfg.SmallVideoMB > 0 && sizeMB > 0 && sizeMB < cfg.SmallVideoMB {
		if len(cfg.SmallVideoDirs) == 0 {
			return fmt.Sprintf("低质小视频（%.1fMB < %.0fMB）", sizeMB, cfg.SmallVideoMB), true
		}
		lowerPath := strings.ToLower(f.RelPath)
		for _, d := range cfg.SmallVideoDirs {
			d = strings.TrimSpace(strings.ToLower(d))
			if d != "" && strings.Contains(lowerPath, d) {
				return fmt.Sprintf("命中目录低质小视频（%.1fMB < %.0fMB）", sizeMB, cfg.SmallVideoMB), true
			}
		}
	}
	return "", false
}

func matchAuthor(name string, rules []AuthorRule) string {
	lower := strings.ToLower(name)
	for _, r := range rules {
		for _, kw := range r.Keywords {
			kw = strings.TrimSpace(strings.ToLower(kw))
			if kw != "" && strings.Contains(lower, kw) {
				return r.Folder
			}
		}
	}
	return ""
}

func classifyArchiveSub(name string) string {
	switch {
	case strings.Contains(name, "酒店") || strings.Contains(name, "偷拍"):
		return "酒店偷拍"
	case strings.Contains(name, "泄密") || strings.Contains(name, "流出"):
		return "泄密"
	case strings.Contains(name, "大神"):
		return "大神"
	case strings.Contains(name, "约炮") || strings.Contains(name, "探花") || strings.Contains(name, "约拍"):
		return "约炮探花"
	default:
		return "其他"
	}
}

func makeTrashItem(id, planID string, f SnapshotExportFile, rel, reason string, locked bool) PlanItem {
	return PlanItem{
		ID: id, PlanID: planID, ActionType: "trash", ExecPhase: 0,
		Category: CatCleanup, SubBucket: "确认垃圾",
		SrcPath: rel, DstPath: "", SuggestedDstPath: "",
		FID: f.FID, SrcCID: f.CID, SHA1: f.SHA1, SizeBytes: f.Size,
		Confidence: "high", ReviewRequired: false,
		DecisionStatus: lockedOr(locked, "auto_ready"),
		Rollbackable:   false, ArkLocked: locked,
		RuleReason: reason,
	}
}

func resolveCollisions(items []PlanItem) {
	used := make(map[string]int)
	for i := range items {
		dst := items[i].DstPath
		if dst == "" {
			continue
		}
		key := strings.ToLower(dst)
		cnt := used[key]
		if cnt > 0 {
			dir := path.Dir(dst)
			base := path.Base(dst)
			ext := ""
			if !items[i].IsDir {
				ext = filepath.Ext(base)
				base = strings.TrimSuffix(base, ext)
			}
			newDst := path.Join(dir, fmt.Sprintf("%s_%d%s", base, cnt, ext))
			items[i].DstPath = newDst
			items[i].SuggestedDstPath = newDst
		}
		used[key] = cnt + 1
	}
}

func isLocked(fid, cid, relPath string, locks ActiveLockInfo) bool {
	if fid != "" && locks.LockedCIDs[fid] {
		return true
	}
	if cid != "" && locks.LockedCIDs[cid] {
		return true
	}
	norm := strings.ToLower(normalizeRel(relPath))
	for _, lp := range locks.LockedPaths {
		lp = strings.ToLower(normalizeRel(lp))
		if lp != "" && (strings.Contains(norm, lp) || strings.Contains(lp, norm)) {
			return true
		}
	}
	return false
}

func lockedOr(locked bool, normal string) string {
	if locked {
		return "skipped"
	}
	return normal
}

func normalizeRel(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	return strings.Trim(p, "/")
}

func matchDynamicCategory(name, ext string, cats []CategoryRule, archiveExtSet map[string]bool) (CategoryRule, string, bool) {
	lowerName := strings.ToLower(name)
	lowerExt := strings.ToLower(ext)
	for _, c := range cats {
		if !c.Enabled || c.Mode == "junk" || c.Mode == "quarantine" || c.Mode == "fallback" {
			continue
		}
		// Skip the primary date_tree fallback unless it has explicit keywords/extensions.
		if c.Mode == "date_tree" && len(c.Keywords) == 0 && len(c.Extensions) == 0 && len(c.SubRules) == 0 {
			continue
		}
		if lowerExt != "" {
			for _, ce := range c.Extensions {
				ce = strings.ToLower(strings.TrimSpace(ce))
				if ce != "" && !strings.HasPrefix(ce, ".") {
					ce = "." + ce
				}
				if ce == lowerExt {
					sub := matchAuthor(name, c.SubRules)
					if sub == "" && c.Mode == "archive" {
						sub = "其他"
					}
					return c, sub, true
				}
			}
		}
		if c.Mode == "archive" {
			if lowerExt != "" && archiveExtSet[lowerExt] {
				sub := matchAuthor(name, c.SubRules)
				if sub == "" {
					sub = "其他"
				}
				return c, sub, true
			}
			continue
		}
		if sub := matchAuthor(name, c.SubRules); sub != "" {
			return c, sub, true
		}
		for _, kw := range c.Keywords {
			kw = strings.ToLower(strings.TrimSpace(kw))
			if kw != "" && strings.Contains(lowerName, kw) {
				return c, "", true
			}
		}
	}
	return CategoryRule{}, "", false
}

func buildDynamicDst(c CategoryRule, sub, cleaned string, dt ExtractedDate) string {
	base := c.TargetPath
	if base == "" {
		base = c.Name
	}
	if c.Mode == "date_tree" {
		if dt.HasYear() && dt.HasMonth() {
			return path.Join(base, fmt.Sprintf("%04d年", dt.Year), dt.YearMonth(), cleaned)
		}
		if dt.HasYear() {
			return path.Join(base, fmt.Sprintf("%04d年", dt.Year), "未标注月份", cleaned)
		}
		return path.Join(base, "未标注日期", cleaned)
	}
	if sub != "" {
		return path.Join(base, sub, cleaned)
	}
	return path.Join(base, cleaned)
}

func resolveActionForItem(defaultAction string, isDir bool) (action string, phase int, rollbackable bool) {
	switch defaultAction {
	case "trash":
		return "trash", 0, false
	case "cleanup", "delete":
		return defaultAction, 1, true
	case "folder_move":
		if isDir {
			return "folder_move", 2, true
		}
		return "file_move", 3, true
	case "file_move":
		if isDir {
			return "folder_move", 2, true
		}
		return "file_move", 3, true
	default:
		if isDir {
			return "folder_move", 2, true
		}
		return "file_move", 3, true
	}
}
