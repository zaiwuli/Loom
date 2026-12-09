package api

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/p115"
)

const planPathIndexTTL = 30 * time.Minute

type planPathEntry struct {
	FID       string `json:"fid"`
	ParentCID string `json:"source_cid"`
	Size      int64  `json:"size,omitempty"`
	IsDir     bool   `json:"is_dir,omitempty"`
}

type planPathIndex struct {
	RootCID      string                   `json:"root_cid"`
	UpdatedAt    int64                    `json:"updated_at"`
	Method       string                   `json:"method,omitempty"`
	Complete     bool                     `json:"complete"`
	RootChildren map[string]bool          `json:"root_children,omitempty"`
	ScannedDirs  map[string]bool          `json:"scanned_dirs,omitempty"`
	Entries      map[string]planPathEntry `json:"entries"`
}

type compressedPlanPathIndex struct {
	RootCID   string `json:"root_cid"`
	UpdatedAt int64  `json:"updated_at"`
	Complete  bool   `json:"complete"`
	Method    string `json:"method,omitempty"`
	Payload   string `json:"payload"` // zlib+base64 of planPathIndex JSON
}

type planIndexResolveResult struct {
	SourceCID      string                   `json:"source_cid"`
	Method         string                   `json:"method"` // cache | search_recursive | targeted_fallback
	FromCache      bool                     `json:"from_cache"`
	Complete       bool                     `json:"complete"`
	APICalls       int                      `json:"api_calls"`
	MatchedCount   int                      `json:"matched_count"`
	CheckedPaths   []string                 `json:"checked_paths,omitempty"`
	Resolved       map[string]planPathEntry `json:"resolved"`
	Truncated      bool                     `json:"truncated"`
	TruncateReason string                   `json:"truncate_reason,omitempty"`
}

type planIndexFetcher interface {
	ListDir(ctx context.Context, cid string) ([]p115.CloudFile, int, error)
	SearchFolders(ctx context.Context, cid string, offset, limit int) (p115.SearchFolderPage, error)
	FilesRecursive(ctx context.Context, cid string, offset int) (p115.FilePage, error)
}

type p115PlanIndexFetcher struct {
	s      *Server
	client *p115.Client
}

func (f p115PlanIndexFetcher) ListDir(ctx context.Context, cid string) ([]p115.CloudFile, int, error) {
	const maxPages = 10
	var out []p115.CloudFile
	offset := 0
	calls := 0
	for pageNum := 0; pageNum < maxPages; pageNum++ {
		if err := f.s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
			return out, calls, err
		}
		calls++
		page, err := f.client.Files(ctx, cid, offset)
		if err != nil {
			return out, calls, err
		}
		out = append(out, page.Files...)
		if page.NextOffset == nil || *page.NextOffset <= offset {
			break
		}
		offset = *page.NextOffset
	}
	return out, calls, nil
}

func (f p115PlanIndexFetcher) SearchFolders(ctx context.Context, cid string, offset, limit int) (p115.SearchFolderPage, error) {
	if err := f.s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
		return p115.SearchFolderPage{}, err
	}
	return f.client.SearchFolders(ctx, cid, offset, limit)
}

func (f p115PlanIndexFetcher) FilesRecursive(ctx context.Context, cid string, offset int) (p115.FilePage, error) {
	if err := f.s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
		return p115.FilePage{}, err
	}
	return f.client.FilesRecursive(ctx, cid, offset)
}

func planPathIndexKey(rootCID string) string {
	cid := strings.TrimSpace(rootCID)
	if cid == "" {
		cid = "0"
	}
	return "plan_path_index_" + cid
}

func (s *Server) loadPlanPathIndex(ctx context.Context, rootCID string) (*planPathIndex, bool) {
	if s.store == nil {
		return nil, false
	}
	var env compressedPlanPathIndex
	ok, err := s.store.GetJSON(ctx, planPathIndexKey(rootCID), &env)
	if err != nil || !ok || env.Payload == "" {
		return nil, false
	}
	if time.Since(time.Unix(env.UpdatedAt, 0)) > planPathIndexTTL {
		return nil, false
	}
	rawComp, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, false
	}
	zr, err := zlib.NewReader(bytes.NewReader(rawComp))
	if err != nil {
		return nil, false
	}
	defer zr.Close()
	rawJSON, err := io.ReadAll(io.LimitReader(zr, 32*1024*1024))
	if err != nil {
		return nil, false
	}
	var idx planPathIndex
	if err := json.Unmarshal(rawJSON, &idx); err != nil {
		return nil, false
	}
	if idx.Entries == nil {
		idx.Entries = make(map[string]planPathEntry)
	}
	if idx.RootChildren == nil {
		idx.RootChildren = make(map[string]bool)
	}
	if idx.ScannedDirs == nil {
		idx.ScannedDirs = make(map[string]bool)
	}
	return &idx, true
}

func (s *Server) savePlanPathIndex(ctx context.Context, idx *planPathIndex) {
	if s.store == nil || idx == nil {
		return
	}
	idx.UpdatedAt = time.Now().Unix()
	rawJSON, err := json.Marshal(idx)
	if err != nil {
		return
	}
	var zbuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&zbuf, zlib.BestSpeed)
	if err != nil {
		return
	}
	if _, err := zw.Write(rawJSON); err != nil {
		_ = zw.Close()
		return
	}
	if err := zw.Close(); err != nil {
		return
	}
	env := compressedPlanPathIndex{
		RootCID:   idx.RootCID,
		UpdatedAt: idx.UpdatedAt,
		Complete:  idx.Complete,
		Method:    idx.Method,
		Payload:   base64.StdEncoding.EncodeToString(zbuf.Bytes()),
	}
	_ = s.store.SetJSON(ctx, planPathIndexKey(idx.RootCID), env)
}

func (s *Server) invalidatePlanPathIndexPaths(ctx context.Context, rootCID string, movedFIDs map[string]bool) {
	if s.store == nil || len(movedFIDs) == 0 {
		return
	}
	idx, ok := s.loadPlanPathIndex(ctx, rootCID)
	if !ok {
		return
	}
	changed := false
	for p, e := range idx.Entries {
		if movedFIDs[e.FID] {
			delete(idx.Entries, p)
			changed = true
		}
	}
	if changed {
		s.savePlanPathIndex(ctx, idx)
	}
}

func normalizePlanLookupPath(p string) string {
	return strings.Trim(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "/")
}

// buildFolderTreeFromSearch reconstructs full relative directory paths under rootCID
// from flat /files/search (fc=1) folder records using each folder's CID and ParentCID.
func buildFolderTreeFromSearch(rootCID string, rootFiles []p115.CloudFile, folders []p115.SearchFolderItem) (map[string]planPathEntry, map[string]string, int) {
	entries := make(map[string]planPathEntry, len(folders)+len(rootFiles))
	cidToRel := make(map[string]string, len(folders)+len(rootFiles))
	childrenByParent := make(map[string][]p115.SearchFolderItem, len(folders))

	for _, f := range folders {
		if f.CID == "" || f.ParentCID == "" || f.Name == "" {
			continue
		}
		childrenByParent[f.ParentCID] = append(childrenByParent[f.ParentCID], f)
	}

	type queueItem struct {
		cid string
		rel string
	}
	visitedCID := map[string]bool{rootCID: true}
	queue := make([]queueItem, 0, len(rootFiles)+len(folders))

	// Seed direct children from rootFiles first so top-level entries are always accurate.
	for _, rf := range rootFiles {
		if rf.FID == "" || rf.Name == "" {
			continue
		}
		entries[rf.Name] = planPathEntry{
			FID:       rf.FID,
			ParentCID: rootCID,
			Size:      rf.Size,
			IsDir:     rf.IsDir,
		}
		if rf.IsDir {
			cidToRel[rf.FID] = rf.Name
			if !visitedCID[rf.FID] {
				visitedCID[rf.FID] = true
				queue = append(queue, queueItem{cid: rf.FID, rel: rf.Name})
			}
		}
	}

	// Also attach direct children under rootCID returned by search if not already seeded.
	searchLinked := 0
	for _, f := range childrenByParent[rootCID] {
		searchLinked++
		if visitedCID[f.CID] {
			continue
		}
		visitedCID[f.CID] = true
		entries[f.Name] = planPathEntry{
			FID:       f.CID,
			ParentCID: rootCID,
			IsDir:     true,
		}
		cidToRel[f.CID] = f.Name
		queue = append(queue, queueItem{cid: f.CID, rel: f.Name})
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range childrenByParent[cur.cid] {
			if visitedCID[child.CID] {
				continue
			}
			visitedCID[child.CID] = true
			rel := cur.rel + "/" + child.Name
			entries[rel] = planPathEntry{
				FID:       child.CID,
				ParentCID: cur.cid,
				IsDir:     true,
			}
			cidToRel[child.CID] = rel
			searchLinked++
			queue = append(queue, queueItem{cid: child.CID, rel: rel})
		}
	}
	return entries, cidToRel, searchLinked
}

func matchPathsFromIndex(idx *planPathIndex, rawPaths []string) (resolved map[string]planPathEntry, unmatchedNorm []string, stripPrefix string) {
	resolved = make(map[string]planPathEntry, len(rawPaths))
	if idx == nil {
		return resolved, nil, ""
	}
	seen := make(map[string]bool, len(rawPaths))
	norms := make([]string, 0, len(rawPaths))
	for _, raw := range rawPaths {
		norm := normalizePlanLookupPath(raw)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		norms = append(norms, norm)
	}
	stripPrefix = detectPlanWrapperPrefix(norms, idx.RootChildren)
	for _, norm := range norms {
		rel := norm
		if stripPrefix != "" {
			rel = strings.TrimPrefix(norm, stripPrefix)
		}
		if e, ok := idx.Entries[rel]; ok && e.FID != "" {
			resolved[norm] = e
		} else {
			unmatchedNorm = append(unmatchedNorm, norm)
		}
	}
	return resolved, unmatchedNorm, stripPrefix
}

func resolvePlanItemsWithFetcher(
	ctx context.Context,
	fetcher planIndexFetcher,
	existingCache *planPathIndex,
	rootCID string,
	rawPaths []string,
	rawPriorityPaths []string,
	forceRefresh bool,
) (*planPathIndex, planIndexResolveResult, error) {
	res := planIndexResolveResult{
		SourceCID: rootCID,
		Resolved:  make(map[string]planPathEntry),
	}

	seen := make(map[string]bool, len(rawPaths)+len(rawPriorityPaths))
	allNorms := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		if n := normalizePlanLookupPath(p); n != "" && !seen[n] {
			seen[n] = true
			allNorms = append(allNorms, n)
		}
	}
	prioSeen := make(map[string]bool, len(rawPriorityPaths))
	prioNorms := make([]string, 0, len(rawPriorityPaths))
	for _, p := range rawPriorityPaths {
		if n := normalizePlanLookupPath(p); n != "" && !prioSeen[n] {
			prioSeen[n] = true
			prioNorms = append(prioNorms, n)
			if !seen[n] {
				seen[n] = true
				allNorms = append(allNorms, n)
			}
		}
	}
	if len(allNorms) == 0 {
		res.Method = "cache"
		res.FromCache = true
		res.Complete = true
		return existingCache, res, nil
	}

	// L0: Try local cache first (0 115 requests).
	if !forceRefresh && existingCache != nil {
		matched, unmatched, _ := matchPathsFromIndex(existingCache, allNorms)
		priorityAllResolved := true
		if len(prioNorms) > 0 {
			for _, pn := range prioNorms {
				if _, ok := matched[pn]; !ok {
					priorityAllResolved = false
					break
				}
			}
		}
		if existingCache.Complete || len(unmatched) == 0 || (len(prioNorms) > 0 && priorityAllResolved) {
			res.Method = "cache"
			res.FromCache = true
			res.Complete = existingCache.Complete
			res.Resolved = matched
			res.MatchedCount = len(matched)
			if existingCache.Complete {
				res.CheckedPaths = allNorms
			} else if len(prioNorms) > 0 {
				res.CheckedPaths = prioNorms
			}
			return existingCache, res, nil
		}
	}

	// Step 1: List rootCID once (needed for both wrapper prefix detection and root children).
	rootFiles, calls, err := fetcher.ListDir(ctx, rootCID)
	res.APICalls += calls
	if err != nil {
		return existingCache, res, fmt.Errorf("列出 115 源目录（CID %s）失败：%w", rootCID, err)
	}
	rootChildren := make(map[string]bool, len(rootFiles))
	hasRootSubdirs := false
	for _, f := range rootFiles {
		rootChildren[f.Name] = true
		if f.IsDir {
			hasRootSubdirs = true
		}
	}

	stripPrefix := detectPlanWrapperPrefix(allNorms, rootChildren)
	needSubdirs := false
	for _, n := range allNorms {
		rel := strings.TrimPrefix(n, stripPrefix)
		if strings.Contains(rel, "/") {
			needSubdirs = true
			break
		}
	}

	// Fast path: every requested path lives directly under rootCID.
	if !needSubdirs {
		idx := &planPathIndex{
			RootCID:      rootCID,
			Method:       "root_direct",
			Complete:     !hasRootSubdirs,
			RootChildren: rootChildren,
			ScannedDirs:  map[string]bool{"": true},
			Entries:      make(map[string]planPathEntry, len(rootFiles)),
		}
		for _, f := range rootFiles {
			if f.FID == "" {
				continue
			}
			idx.Entries[f.Name] = planPathEntry{
				FID:       f.FID,
				ParentCID: rootCID,
				Size:      f.Size,
				IsDir:     f.IsDir,
			}
		}
		matched, _, _ := matchPathsFromIndex(idx, allNorms)
		res.Method = "root_direct"
		res.Complete = true
		res.Resolved = matched
		res.MatchedCount = len(matched)
		res.CheckedPaths = allNorms
		return idx, res, nil
	}

	// L1: Bulk cross-level index via /files/search (fc=1, folders only) + FilesRecursive (1150 files/page).
	searchOK := false
	var allSearchFolders []p115.SearchFolderItem
	if hasRootSubdirs {
		const maxSearchPages = 10
		const searchHardLimit = 10000
		offset := 0
		searchFailed := false
		for pageNum := 0; pageNum < maxSearchPages; pageNum++ {
			if ctx.Err() != nil {
				return existingCache, res, ctx.Err()
			}
			res.APICalls++
			sp, serr := fetcher.SearchFolders(ctx, rootCID, offset, 10000)
			if serr != nil {
				searchFailed = true
				break
			}
			if sp.TotalCount > searchHardLimit {
				searchFailed = true
				break
			}
			allSearchFolders = append(allSearchFolders, sp.Folders...)
			if sp.NextOffset == nil || *sp.NextOffset <= offset {
				break
			}
			offset = *sp.NextOffset
		}
		if !searchFailed && len(allSearchFolders) > 0 {
			entries, cidToRel, linked := buildFolderTreeFromSearch(rootCID, rootFiles, allSearchFolders)
			// Verify search returned usable parent links from rootCID (otherwise fall back cleanly to L2).
			if linked > 0 {
				searchOK = true
				idx := &planPathIndex{
					RootCID:      rootCID,
					Method:       "search_recursive",
					Complete:     false,
					RootChildren: rootChildren,
					ScannedDirs:  map[string]bool{"": true},
					Entries:      entries,
				}
				// Check whether all requested paths are already matched (e.g. atomic directories only).
				matched, unmatched, _ := matchPathsFromIndex(idx, allNorms)
				if len(unmatched) == 0 {
					idx.Complete = false // files not yet indexed, only folders; still cache folders!
					res.Method = "search_recursive"
					res.Complete = true
					res.Resolved = matched
					res.MatchedCount = len(matched)
					res.CheckedPaths = allNorms
					return idx, res, nil
				}

				// Fetch descendant files in bulk (up to 1150 files per HTTP request via FilesRecursive).
				const maxFilePages = 25
				fileOffset := 0
				filesComplete := true
				for pageNum := 0; pageNum < maxFilePages; pageNum++ {
					if ctx.Err() != nil {
						return existingCache, res, ctx.Err()
					}
					res.APICalls++
					fp, ferr := fetcher.FilesRecursive(ctx, rootCID, fileOffset)
					if ferr != nil {
						filesComplete = false
						res.Truncated = true
						res.TruncateReason = fmt.Sprintf("批量拉取文件索引在第 %d 页中止（已保留已匹配项）：%v", pageNum+1, ferr)
						break
					}
					for _, f := range fp.Files {
						if f.FID == "" || f.Name == "" {
							continue
						}
						var rel string
						if f.CID == rootCID || f.CID == "" {
							rel = f.Name
						} else if parentRel, ok := cidToRel[f.CID]; ok {
							rel = parentRel + "/" + f.Name
						} else {
							continue
						}
						idx.Entries[rel] = planPathEntry{
							FID:       f.FID,
							ParentCID: f.CID,
							Size:      f.Size,
							IsDir:     false,
						}
					}
					if fp.NextOffset == nil || *fp.NextOffset <= fileOffset {
						break
					}
					if pageNum == maxFilePages-1 {
						filesComplete = false
						res.Truncated = true
						res.TruncateReason = fmt.Sprintf("目录文件数超过单次批量索引上限（约 %d 个），已匹配前 %d 页内条目", maxFilePages*1150, maxFilePages)
						break
					}
					fileOffset = *fp.NextOffset
				}
				idx.Complete = filesComplete
				matched, _, _ = matchPathsFromIndex(idx, allNorms)
				res.Method = "search_recursive"
				res.Complete = filesComplete
				res.Resolved = matched
				res.MatchedCount = len(matched)
				if filesComplete {
					res.CheckedPaths = allNorms
				}
				return idx, res, nil
			}
		}
	}

	// L2 Automatic Fallback: targeted ancestor resolution scoped to priority batch (avoids listing hundreds of folders at once)
	// while incrementally merging discovered directories into the local SQLite cache.
	_ = searchOK
	idx := existingCache
	if forceRefresh || idx == nil {
		idx = &planPathIndex{
			RootCID:      rootCID,
			Method:       "targeted_fallback",
			Complete:     false,
			RootChildren: rootChildren,
			ScannedDirs:  map[string]bool{"": true},
			Entries:      make(map[string]planPathEntry, len(rootFiles)),
		}
	} else {
		idx.Method = "targeted_fallback"
		idx.RootChildren = rootChildren
		if idx.ScannedDirs == nil {
			idx.ScannedDirs = map[string]bool{}
		}
		idx.ScannedDirs[""] = true
	}

	dirCID := make(map[string]string, 64)
	for rel, e := range idx.Entries {
		if e.IsDir && e.FID != "" {
			dirCID[rel] = e.FID
		}
	}
	for _, f := range rootFiles {
		if f.FID == "" {
			continue
		}
		idx.Entries[f.Name] = planPathEntry{
			FID:       f.FID,
			ParentCID: rootCID,
			Size:      f.Size,
			IsDir:     f.IsDir,
		}
		if f.IsDir {
			dirCID[f.Name] = f.FID
		}
	}

	targetNorms := prioNorms
	if len(targetNorms) == 0 {
		const fallbackBatchCap = 50
		if len(allNorms) > fallbackBatchCap {
			targetNorms = allNorms[:fallbackBatchCap]
			res.Truncated = true
			res.TruncateReason = fmt.Sprintf("115 批量目录搜索不可用，已自动降级为按批定向同步（优先解析前 %d 项，执行时将自动续查并缓存）", fallbackBatchCap)
		} else {
			targetNorms = allNorms
		}
	}

	neededDirSet := make(map[string]bool)
	targetRelByNorm := make(map[string]string, len(targetNorms))
	for _, norm := range targetNorms {
		rel := strings.TrimPrefix(norm, stripPrefix)
		targetRelByNorm[norm] = rel
		parts := strings.Split(rel, "/")
		for depth := 1; depth < len(parts); depth++ {
			d := strings.Join(parts[:depth], "/")
			if !idx.ScannedDirs[d] {
				neededDirSet[d] = true
			}
		}
	}

	neededDirs := make([]string, 0, len(neededDirSet))
	for d := range neededDirSet {
		neededDirs = append(neededDirs, d)
	}
	sort.Slice(neededDirs, func(i, j int) bool {
		di := strings.Count(neededDirs[i], "/")
		dj := strings.Count(neededDirs[j], "/")
		if di != dj {
			return di < dj
		}
		return neededDirs[i] < neededDirs[j]
	})

	const maxFallbackDirs = 60
	visited := 0
	for _, dir := range neededDirs {
		if ctx.Err() != nil {
			return idx, res, ctx.Err()
		}
		cid := dirCID[dir]
		if cid == "" {
			// Parent directory doesn't exist under rootCID; mark scanned so we don't retry.
			idx.ScannedDirs[dir] = true
			continue
		}
		if visited >= maxFallbackDirs {
			res.Truncated = true
			res.TruncateReason = fmt.Sprintf("降级定向模式单次最多同步 %d 个目录，已缓存当前批次结果，执行下一批时将自动续查", maxFallbackDirs)
			break
		}
		visited++
		children, dirCalls, lerr := fetcher.ListDir(ctx, cid)
		res.APICalls += dirCalls
		if lerr != nil {
			if ctx.Err() != nil {
				return idx, res, ctx.Err()
			}
			res.Truncated = true
			res.TruncateReason = fmt.Sprintf("降级同步目录中途暂停（已扫描 %d 个目录）：%v", visited, lerr)
			break
		}
		idx.ScannedDirs[dir] = true
		for _, f := range children {
			if f.FID == "" {
				continue
			}
			childRel := dir + "/" + f.Name
			idx.Entries[childRel] = planPathEntry{
				FID:       f.FID,
				ParentCID: cid,
				Size:      f.Size,
				IsDir:     f.IsDir,
			}
			if f.IsDir {
				dirCID[childRel] = f.FID
			}
		}
	}

	matched, _, _ := matchPathsFromIndex(idx, allNorms)
	checked := make([]string, 0, len(targetNorms))
	for _, norm := range targetNorms {
		rel := targetRelByNorm[norm]
		parentDir := ""
		if i := strings.LastIndex(rel, "/"); i >= 0 {
			parentDir = rel[:i]
		}
		if idx.ScannedDirs[parentDir] || matched[norm].FID != "" {
			checked = append(checked, norm)
		}
	}

	res.Method = "targeted_fallback"
	res.Complete = false
	res.Resolved = matched
	res.MatchedCount = len(matched)
	res.CheckedPaths = checked
	return idx, res, nil
}

func (s *Server) resolvePlanItemsBatch(
	ctx context.Context,
	rootCID string,
	paths []string,
	priorityPaths []string,
	forceRefresh bool,
) (planIndexResolveResult, error) {
	cid := strings.TrimSpace(rootCID)
	if cid == "" {
		s.mu.RLock()
		cid = strings.TrimSpace(s.p115.CloudRootCID)
		s.mu.RUnlock()
	}
	if cid == "" {
		cid = "0"
	}

	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return planIndexResolveResult{SourceCID: cid}, fmt.Errorf("请先配置 115 Cookie")
	}

	existing, _ := s.loadPlanPathIndex(ctx, cid)
	newIdx, res, err := resolvePlanItemsWithFetcher(
		ctx,
		p115PlanIndexFetcher{s: s, client: client},
		existing,
		cid,
		paths,
		priorityPaths,
		forceRefresh,
	)
	if newIdx != nil && !res.FromCache {
		s.savePlanPathIndex(ctx, newIdx)
	}
	if err == nil && !res.FromCache {
		s.store.AppendLog(ctx, "workbench", "info", fmt.Sprintf("115 路径索引同步完成（模式=%s，请求 %d 次，匹配 %d 项，完整=%v）", res.Method, res.APICalls, res.MatchedCount, res.Complete))
	}
	return res, err
}

func (s *Server) handleResolvePlanItems(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceCID     string   `json:"source_cid"`
		Paths         []string `json:"paths"`
		PriorityPaths []string `json:"priority_paths"`
		ForceRefresh  bool     `json:"force_refresh"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	res, err := s.resolvePlanItemsBatch(r.Context(), req.SourceCID, req.Paths, req.PriorityPaths, req.ForceRefresh)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "Cookie") {
			status = http.StatusPreconditionFailed
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"source_cid":      res.SourceCID,
		"method":          res.Method,
		"from_cache":      res.FromCache,
		"complete":        res.Complete,
		"api_calls":       res.APICalls,
		"matched_count":   res.MatchedCount,
		"checked_paths":   res.CheckedPaths,
		"resolved":        res.Resolved,
		"truncated":       res.Truncated,
		"truncate_reason": res.TruncateReason,
	})
}
