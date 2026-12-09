package api

import (
	"context"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/plan"
)

func pathPartsHasPrefix(full, prefix []string) bool {
	if len(prefix) > len(full) {
		return false
	}
	for i := range prefix {
		if !strings.EqualFold(strings.TrimSpace(full[i]), strings.TrimSpace(prefix[i])) {
			return false
		}
	}
	return true
}

func resolveYearOverridesForExport(
	ctx context.Context,
	dirPathFn func(ctx context.Context, cid string) ([]string, error),
	rootCID string,
	rulesSnap *archive.RuleConfig,
) (string, []plan.ResolvedYearOverride) {
	if rulesSnap == nil || len(rulesSnap.FolderYearOverrides) == 0 {
		var rootPath string
		if dirPathFn != nil && rootCID != "" && rootCID != "0" {
			if parts, err := dirPathFn(ctx, rootCID); err == nil {
				rootPath = strings.Join(parts, "/")
			}
		}
		return rootPath, nil
	}

	var rootParts []string
	if dirPathFn != nil && rootCID != "" && rootCID != "0" {
		if parts, err := dirPathFn(ctx, rootCID); err == nil {
			rootParts = parts
		}
	}
	rootPath := strings.Join(rootParts, "/")

	resolved := make([]plan.ResolvedYearOverride, 0, len(rulesSnap.FolderYearOverrides))
	for i := range rulesSnap.FolderYearOverrides {
		ov := &rulesSnap.FolderYearOverrides[i]
		if ov.Year < 1990 || ov.Year > 2099 {
			continue
		}
		cid := strings.TrimSpace(ov.CID)
		if cid != "" {
			if cid == rootCID {
				ov.Folder = "/"
				resolved = append(resolved, plan.ResolvedYearOverride{
					CID:     cid,
					RelPath: "",
					Scope:   "root",
					Year:    ov.Year,
				})
				continue
			}
			if dirPathFn == nil {
				continue
			}
			ovParts, err := dirPathFn(ctx, cid)
			if err != nil || len(ovParts) == 0 {
				continue
			}
			if len(rootParts) == 0 || pathPartsHasPrefix(ovParts, rootParts) {
				rel := strings.Join(ovParts[len(rootParts):], "/")
				scope := "subdir"
				if rel == "" {
					scope = "root"
					ov.Folder = "/"
				} else {
					ov.Folder = rel
				}
				resolved = append(resolved, plan.ResolvedYearOverride{
					CID:     cid,
					RelPath: rel,
					Scope:   scope,
					Year:    ov.Year,
				})
			} else if pathPartsHasPrefix(rootParts, ovParts) {
				// Overridden CID is an ancestor of rootCID -> applies to the entire exported tree.
				ov.Folder = "/"
				resolved = append(resolved, plan.ResolvedYearOverride{
					CID:     cid,
					RelPath: "",
					Scope:   "root",
					Year:    ov.Year,
				})
			} else {
				// Outside this exported root: populate readable path on rules_snapshot for reference,
				// but do not add to active YearOverrides for this tree.
				ov.Folder = strings.Join(ovParts, "/")
			}
			continue
		}
		kw := strings.TrimSpace(ov.Keyword)
		if kw != "" {
			resolved = append(resolved, plan.ResolvedYearOverride{
				Scope:   "keyword",
				Keyword: kw,
				Year:    ov.Year,
			})
		}
	}

	// Sort most-specific subdir first, root ("") last, keywords after CID rules.
	sort.SliceStable(resolved, func(i, j int) bool {
		rank := func(r plan.ResolvedYearOverride) int {
			switch r.Scope {
			case "subdir":
				return 0
			case "root":
				return 1
			default:
				return 2
			}
		}
		ri, rj := rank(resolved[i]), rank(resolved[j])
		if ri != rj {
			return ri < rj
		}
		di, dj := strings.Count(resolved[i].RelPath, "/"), strings.Count(resolved[j].RelPath, "/")
		if di != dj {
			return di > dj
		}
		return resolved[i].RelPath < resolved[j].RelPath
	})

	return rootPath, resolved
}

var protectedEmptyExportDirNames = map[string]bool{
	"离线下载": true,
	"解压输出": true,
	"原包留存": true,
	"归档区":  true,
	"历史归档": true,
	"异常待查": true,
	"待清理":  true,
	"待删除":  true,
	"过渡待定": true,
	"默认归档": true,
}

func detectEmptyDirsInTree(nodes []plan.TreeNode, todayStr string) []string {
	if len(nodes) == 0 {
		return nil
	}
	hasChild := make(map[string]bool, len(nodes)/2)
	for _, n := range nodes {
		p := normalizePlanLookupPath(n.Path)
		if p == "" {
			continue
		}
		for idx := strings.LastIndex(p, "/"); idx > 0; idx = strings.LastIndex(p, "/") {
			p = p[:idx]
			if hasChild[p] {
				break
			}
			hasChild[p] = true
		}
	}

	const maxEmptyDirs = 2000
	var emptyDirs []string
	seen := make(map[string]bool)
	for _, n := range nodes {
		if !n.IsDir {
			continue
		}
		p := normalizePlanLookupPath(n.Path)
		if p == "" || seen[p] || hasChild[p] {
			continue
		}
		base := path.Base(p)
		if protectedEmptyExportDirNames[base] || (todayStr != "" && base == todayStr) {
			continue
		}
		seen[p] = true
		emptyDirs = append(emptyDirs, p)
		if len(emptyDirs) >= maxEmptyDirs {
			break
		}
	}
	sort.Strings(emptyDirs)
	return emptyDirs
}

func collectTreeDuplicates(
	ctx context.Context,
	fetchPage func(ctx context.Context, offset int) (p115.FilePage, error),
	nodes []plan.TreeNode,
	outIdx OutputSHA1Index,
	cachedIdx *planPathIndex,
) []plan.DuplicateGroup {
	if fetchPage == nil || len(nodes) == 0 {
		return nil
	}

	fidToPath := make(map[string]string, len(nodes))
	baseToPaths := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		if n.IsDir {
			continue
		}
		p := normalizePlanLookupPath(n.Path)
		if p == "" {
			continue
		}
		if n.FID != "" {
			fidToPath[n.FID] = p
		}
		base := path.Base(p)
		baseToPaths[base] = append(baseToPaths[base], p)
	}
	if cachedIdx != nil {
		for rel, e := range cachedIdx.Entries {
			if !e.IsDir && e.FID != "" {
				if _, ok := fidToPath[e.FID]; !ok {
					fidToPath[e.FID] = rel
				}
			}
		}
	}

	type shaItem struct {
		fid  string
		name string
		size int64
	}
	bySHA := make(map[string][]shaItem, 256)
	const maxPages = 15
	const budget = 25 * time.Second
	start := time.Now()
	offset := 0
	for pageNum := 0; pageNum < maxPages; pageNum++ {
		if ctx.Err() != nil || time.Since(start) >= budget {
			break
		}
		page, err := fetchPage(ctx, offset)
		if err != nil {
			break
		}
		for _, f := range page.Files {
			if f.IsDir {
				continue
			}
			sh := strings.ToLower(strings.TrimSpace(f.SHA1))
			if sh == "" {
				continue
			}
			bySHA[sh] = append(bySHA[sh], shaItem{fid: f.FID, name: f.Name, size: f.Size})
		}
		if page.NextOffset == nil || *page.NextOffset <= offset {
			break
		}
		offset = *page.NextOffset
	}

	const maxGroups = 1000
	var groups []plan.DuplicateGroup
	for sh, list := range bySHA {
		libMatch := ""
		if outIdx.Entries != nil {
			libMatch = strings.TrimSpace(outIdx.Entries[sh])
		}
		if len(list) < 2 && libMatch == "" {
			continue
		}
		pathSet := make(map[string]bool)
		var matchedPaths []string
		var unmapped []string
		nameCountInGroup := make(map[string]int)
		for _, it := range list {
			nameCountInGroup[it.name]++
		}
		for _, it := range list {
			if p, ok := fidToPath[it.fid]; ok && p != "" {
				if !pathSet[p] {
					pathSet[p] = true
					matchedPaths = append(matchedPaths, p)
				}
				continue
			}
			cands := baseToPaths[it.name]
			if len(cands) == 1 || (len(cands) > 1 && len(cands) == nameCountInGroup[it.name]) {
				for _, p := range cands {
					if !pathSet[p] {
						pathSet[p] = true
						matchedPaths = append(matchedPaths, p)
					}
				}
			} else if len(cands) > 0 {
				unmapped = append(unmapped, it.name)
			}
		}
		if len(matchedPaths) == 0 && len(unmapped) == 0 {
			continue
		}
		if len(matchedPaths) < 2 && libMatch == "" && len(unmapped) == 0 {
			continue
		}
		sort.Strings(matchedPaths)
		sort.Strings(unmapped)
		groups = append(groups, plan.DuplicateGroup{
			SHA1:          sh,
			Size:          list[0].size,
			ExistsInLib:   libMatch,
			Paths:         matchedPaths,
			UnmappedNames: unmapped,
		})
		if len(groups) >= maxGroups {
			break
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Size != groups[j].Size {
			return groups[i].Size > groups[j].Size
		}
		return groups[i].SHA1 < groups[j].SHA1
	})
	return groups
}

func (s *Server) buildEnrichedTreeExport(
	ctx context.Context,
	client *p115.Client,
	rootCID string,
	sourceTag string,
	nodes []plan.TreeNode,
) plan.TreeExport {
	var rulesSnap *archive.RuleConfig
	if s.store != nil {
		if rc, rerr := s.store.LoadRules(ctx); rerr == nil {
			rulesSnap = &rc
		}
	}

	var dirPathFn func(ctx context.Context, cid string) ([]string, error)
	var recFilesFn func(ctx context.Context, offset int) (p115.FilePage, error)
	if client != nil && rootCID != "" {
		dirPathFn = func(c context.Context, targetCID string) ([]string, error) {
			if err := s.gateway.Acquire(c, p115.P0Interactive); err != nil {
				return nil, err
			}
			return client.DirectoryPath(c, targetCID)
		}
		recFilesFn = func(c context.Context, offset int) (p115.FilePage, error) {
			if err := s.gateway.Acquire(c, p115.P1ActiveTask); err != nil {
				return p115.FilePage{}, err
			}
			return client.FilesRecursive(c, rootCID, offset)
		}
	}

	rootPath, yearOverrides := resolveYearOverridesForExport(ctx, dirPathFn, rootCID, rulesSnap)
	emptyDirs := detectEmptyDirsInTree(nodes, time.Now().Format("2006-01-02"))

	var outIdx OutputSHA1Index
	var cachedIdx *planPathIndex
	if s.store != nil {
		outIdx = s.loadOutputSHA1Index(ctx)
		if rootCID != "" {
			cachedIdx, _ = s.loadPlanPathIndex(ctx, rootCID)
		}
	}
	var duplicates []plan.DuplicateGroup
	if recFilesFn != nil && sourceTag != "external_txt" {
		duplicates = collectTreeDuplicates(ctx, recFilesFn, nodes, outIdx, cachedIdx)
	}

	return plan.TreeExport{
		Version:       1,
		RootCID:       rootCID,
		RootPath:      rootPath,
		Source:        sourceTag,
		RulesSnapshot: rulesSnap,
		YearOverrides: yearOverrides,
		EmptyDirs:     emptyDirs,
		Duplicates:    duplicates,
		Nodes:         nodes,
	}
}
