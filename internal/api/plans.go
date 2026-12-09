package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/plan"
)

var reGitHubRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func normalizeGitHubRepo(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(strings.ToLower(s), "http://") || strings.HasPrefix(strings.ToLower(s), "https://") {
		u, err := url.Parse(s)
		if err != nil || (!strings.EqualFold(u.Host, "github.com") && !strings.EqualFold(u.Host, "www.github.com")) {
			return "", fmt.Errorf("无效的 GitHub 仓库地址，请填写 owner/repo（如 zaiwuli/loom-plans）")
		}
		s = u.Path
	}
	s = strings.Trim(strings.TrimSpace(s), "/")
	s = strings.TrimSuffix(s, ".git")
	if !reGitHubRepo.MatchString(s) {
		return "", fmt.Errorf("无效的 GitHub 仓库格式，请填写 owner/repo（如 zaiwuli/loom-plans）")
	}
	return s, nil
}

type GitPlanConfig struct {
	Repo               string `json:"repo"`      // e.g. zaiwuli/loom-plans
	Branch             string `json:"branch"`    // default main
	PlansDir           string `json:"plans_dir"` // default plans
	TreesDir           string `json:"trees_dir"` // default trees
	ProxyURL           string `json:"proxy_url,omitempty"`
	EffectiveProxyURL  string `json:"effective_proxy_url,omitempty"`
	AutoCleanAfterExec bool   `json:"auto_clean_after_exec"`
	Token              string `json:"token,omitempty"`
	TokenSealed        string `json:"token_sealed,omitempty"`
	HasToken           bool   `json:"has_token"`
}

func (s *Server) resolveGitEffectiveProxy(ctx context.Context, explicitProxy string) string {
	p := strings.TrimSpace(explicitProxy)
	if strings.EqualFold(p, "direct") || strings.EqualFold(p, "none") {
		return ""
	}
	if p != "" {
		return p
	}
	tgCfg, _ := s.loadTelegramConfig(ctx)
	return strings.TrimSpace(tgCfg.ProxyURL)
}

func (s *Server) loadGitPlanConfig(ctx context.Context) (GitPlanConfig, string) {
	cfg := GitPlanConfig{Repo: "zaiwuli/loom-plans", Branch: "main", PlansDir: "plans", TreesDir: "trees"}
	_, _ = s.store.GetJSON(ctx, "git_plan_config", &cfg)
	if strings.TrimSpace(cfg.Branch) == "" {
		cfg.Branch = "main"
	}
	if strings.TrimSpace(cfg.PlansDir) == "" {
		cfg.PlansDir = "plans"
	}
	if strings.TrimSpace(cfg.TreesDir) == "" {
		cfg.TreesDir = "trees"
	}
	cfg.ProxyURL = strings.TrimSpace(cfg.ProxyURL)
	cfg.EffectiveProxyURL = s.resolveGitEffectiveProxy(ctx, cfg.ProxyURL)
	plainToken := ""
	if cfg.TokenSealed != "" {
		if dec, err := s.store.OpenString(cfg.TokenSealed); err == nil {
			plainToken = strings.TrimSpace(dec)
		}
	}
	cfg.HasToken = plainToken != ""
	cfg.Token = ""
	cfg.TokenSealed = ""
	return cfg, plainToken
}

func (s *Server) handleGetGitPlan(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.loadGitPlanConfig(r.Context())
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutGitPlan(w http.ResponseWriter, r *http.Request) {
	var req GitPlanConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	cur, oldToken := s.loadGitPlanConfig(r.Context())
	normRepo, err := normalizeGitHubRepo(req.Repo)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cur.Repo = normRepo
	if b := strings.TrimSpace(req.Branch); b != "" {
		cur.Branch = b
	}
	if d := strings.Trim(strings.TrimSpace(req.PlansDir), "/"); d != "" {
		cur.PlansDir = d
	}
	if td := strings.Trim(strings.TrimSpace(req.TreesDir), "/"); td != "" {
		cur.TreesDir = td
	}
	proxyURL := strings.TrimSpace(req.ProxyURL)
	if proxyURL != "" && !strings.EqualFold(proxyURL, "direct") && !strings.EqualFold(proxyURL, "none") {
		if pu, err := url.Parse(proxyURL); err != nil || (pu.Scheme != "http" && pu.Scheme != "https" && pu.Scheme != "socks5") || pu.Host == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Git 代理地址仅支持 http://、https://、socks5://，或留空/填 direct"})
			return
		}
	}
	cur.ProxyURL = proxyURL
	cur.EffectiveProxyURL = ""
	cur.AutoCleanAfterExec = req.AutoCleanAfterExec
	tokenToSave := oldToken
	if t := strings.TrimSpace(req.Token); t != "" {
		tokenToSave = t
	}
	if tokenToSave != "" {
		sealed, err := s.store.SealString(tokenToSave)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		cur.TokenSealed = sealed
		cur.HasToken = true
	}
	if err := s.store.SetJSON(r.Context(), "git_plan_config", cur); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	cur.TokenSealed = ""
	cur.EffectiveProxyURL = s.resolveGitEffectiveProxy(r.Context(), cur.ProxyURL)
	s.store.AppendLog(r.Context(), "workbench", "info", "已保存 Git 整理方案仓库配置："+cur.Repo)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": cur})
}

func (s *Server) handleEncodeTxtTree(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text    string `json:"text"`
		RootCID string `json:"root_cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	nodes := plan.Parse115TextTree(req.Text)
	if len(nodes) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未解析到有效的目录树内容"})
		return
	}
	var rulesSnap *archive.RuleConfig
	if rc, rerr := s.store.LoadRules(r.Context()); rerr == nil {
		rulesSnap = &rc
	}
	encoded, err := plan.Encode(plan.TreeExport{
		Version:       1,
		RootCID:       strings.TrimSpace(req.RootCID),
		Source:        "external_txt",
		RulesSnapshot: rulesSnap,
		Nodes:         nodes,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"count":    len(nodes),
		"filename": fmt.Sprintf("tree_%s.loom.tree", time.Now().Format("20060102_150405")),
		"encoded":  encoded,
	})
}

func (s *Server) walk115Tree(ctx context.Context, client *p115.Client, rootCID string, maxDepth int) ([]plan.TreeNode, map[string]string, map[string]string, bool, string, error) {
	type walkItem struct {
		cid    string
		prefix string
		depth  int
	}
	queue := []walkItem{{cid: rootCID, prefix: "", depth: 0}}
	nodes := make([]plan.TreeNode, 0, 256)
	pathToParent := make(map[string]string, 256)
	fidToParent := make(map[string]string, 256)
	const maxFolders = 200
	const maxNodes = 8000
	const maxPages = 5
	visited := 0
	truncated := false
	truncReason := ""

	for len(queue) > 0 && visited < maxFolders && len(nodes) < maxNodes {
		if ctx.Err() != nil {
			return nodes, pathToParent, fidToParent, truncated, truncReason, ctx.Err()
		}
		cur := queue[0]
		queue = queue[1:]
		visited++

		offset := 0
		for pageNum := 0; pageNum < maxPages && len(nodes) < maxNodes; pageNum++ {
			if err := s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
				return nodes, pathToParent, fidToParent, truncated, truncReason, err
			}
			page, err := client.Files(ctx, cur.cid, offset)
			if err != nil {
				return nodes, pathToParent, fidToParent, truncated, truncReason, err
			}
			for _, f := range page.Files {
				rel := f.Name
				if cur.prefix != "" {
					rel = cur.prefix + "/" + f.Name
				}
				nodes = append(nodes, plan.TreeNode{
					FID:       f.FID,
					ParentCID: cur.cid,
					Path:      rel,
					IsDir:     f.IsDir,
					Size:      f.Size,
				})
				pathToParent[rel] = cur.cid
				if f.FID != "" {
					fidToParent[f.FID] = cur.cid
				}
				if f.IsDir && f.FID != "" && cur.depth+1 < maxDepth {
					queue = append(queue, walkItem{cid: f.FID, prefix: rel, depth: cur.depth + 1})
				}
				if len(nodes) >= maxNodes {
					truncated = true
					truncReason = fmt.Sprintf("目录总条目达到 %d 项安全上限，部分深层文件未完全遍历", maxNodes)
					break
				}
			}
			if page.NextOffset == nil || *page.NextOffset <= offset {
				break
			}
			if pageNum == maxPages-1 {
				truncated = true
				if truncReason == "" {
					truncReason = fmt.Sprintf("单个子目录超过 %d 页，部分条目未完全遍历", maxPages)
				}
			}
			offset = *page.NextOffset
		}
	}
	if !truncated && len(queue) > 0 && visited >= maxFolders {
		truncated = true
		truncReason = fmt.Sprintf("子文件夹数量超过 %d 个安全上限，建议缩小所选源目录或调低深度分批处理", maxFolders)
	}
	return nodes, pathToParent, fidToParent, truncated, truncReason, nil
}

func (s *Server) handleExport115Tree(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CID      string `json:"cid"`
		MaxDepth *int   `json:"max_depth"`
		Mode     string `json:"mode"` // "cloud_full" | "walk"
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

	cid := strings.TrimSpace(req.CID)
	if cid == "" {
		cid = strings.TrimSpace(rootCID)
	}
	if cid == "" {
		cid = "0"
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "cloud_full" || (mode == "" && req.MaxDepth != nil && *req.MaxDepth == 0) {
		s.export115TreeCloudFull(w, r, client, cid)
		return
	}

	maxDepth := 3
	if req.MaxDepth != nil && *req.MaxDepth >= 1 && *req.MaxDepth <= 5 {
		maxDepth = *req.MaxDepth
	}

	nodes, _, _, truncated, truncReason, err := s.walk115Tree(r.Context(), client, cid, maxDepth)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	var rulesSnap *archive.RuleConfig
	if rc, rerr := s.store.LoadRules(r.Context()); rerr == nil {
		rulesSnap = &rc
	}
	encoded, err := plan.Encode(plan.TreeExport{
		Version:       1,
		RootCID:       cid,
		Source:        "loom_115",
		RulesSnapshot: rulesSnap,
		Nodes:         nodes,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("已导出脱敏目录清单（CID %s，共 %d 项，截断=%v）", cid, len(nodes), truncated))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"mode":            "walk",
		"root_cid":        cid,
		"count":           len(nodes),
		"truncated":       truncated,
		"truncate_reason": truncReason,
		"filename":        fmt.Sprintf("loom_%s_%s.loom.tree", cid, time.Now().Format("20060102_150405")),
		"encoded":         encoded,
	})
}

func (s *Server) export115TreeCloudFull(w http.ResponseWriter, r *http.Request, client *p115.Client, cid string) {
	ctx := r.Context()
	nodes, status, err := s.collectCloudFullNodes(ctx, client, cid)
	if err != nil {
		s.store.AppendLog(ctx, "workbench", "warn", fmt.Sprintf("115 云端导出目录清单失败（CID %s）：%v", cid, err))
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	var rulesSnap *archive.RuleConfig
	if rc, rerr := s.store.LoadRules(ctx); rerr == nil {
		rulesSnap = &rc
	}
	encoded, err := plan.Encode(plan.TreeExport{
		Version:       1,
		RootCID:       cid,
		Source:        "loom_115_cloud_export",
		RulesSnapshot: rulesSnap,
		Nodes:         nodes,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(ctx, "workbench", "info", fmt.Sprintf("已通过 115 云端导出全部层级目录清单（CID %s，共 %d 项）", cid, len(nodes)))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"mode":            "cloud_full",
		"root_cid":        cid,
		"count":           len(nodes),
		"truncated":       false,
		"truncate_reason": "",
		"filename":        fmt.Sprintf("loom_full_%s_%s.loom.tree", cid, time.Now().Format("20060102_150405")),
		"encoded":         encoded,
	})
}

// detectPlanWrapperPrefix detects a redundant outer wrapper prefix (e.g. "123/" or "根目录/123/")
// emitted by 115 cloud dir export when every lookup path starts with that prefix, the first segment
// does NOT exist directly under rootCID, and stripping the prefix matches at least one real child of rootCID.
func detectPlanWrapperPrefix(paths []string, rootChildren map[string]bool) string {
	if len(paths) == 0 || len(rootChildren) == 0 {
		return ""
	}
	sample := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.Trim(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "/")
		if p != "" {
			sample = append(sample, p)
		}
	}
	if len(sample) == 0 {
		return ""
	}
	firstSeg := strings.SplitN(sample[0], "/", 2)[0]
	if rootChildren[firstSeg] {
		return ""
	}
	for depth := 1; depth <= 2; depth++ {
		parts0 := strings.Split(sample[0], "/")
		if len(parts0) <= depth {
			continue
		}
		candPrefix := strings.Join(parts0[:depth], "/") + "/"
		allMatch := true
		hitChild := false
		for _, p := range sample {
			if !strings.HasPrefix(p, candPrefix) {
				allMatch = false
				break
			}
			rest := strings.TrimPrefix(p, candPrefix)
			nextSeg := strings.SplitN(rest, "/", 2)[0]
			if rootChildren[nextSeg] {
				hitChild = true
			}
		}
		if allMatch && hitChild {
			return candPrefix
		}
	}
	return ""
}

func (s *Server) listAll115DirItems(ctx context.Context, client *p115.Client, cid string) ([]p115.CloudFile, error) {
	const maxPages = 10
	var out []p115.CloudFile
	offset := 0
	for pageNum := 0; pageNum < maxPages; pageNum++ {
		if err := s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
			return out, err
		}
		page, err := client.Files(ctx, cid, offset)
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

// resolvePlanPathsOn115 resolves exact relative paths from a plan against 115 by listing only
// the ancestor directories referenced by the plan items (supporting arbitrary depth and auto-stripping
// redundant export wrapper root prefixes like "123/" or "根目录/123/").
func resolvePlanPathsOn115(
	ctx context.Context,
	listDir func(ctx context.Context, cid string) ([]p115.CloudFile, error),
	rootCID string,
	origPaths []string,
) (map[string]string, map[string]int64, map[string]string, bool, string, error) {
	pathToFID := make(map[string]string, len(origPaths))
	pathToSize := make(map[string]int64, len(origPaths))
	pathToParent := make(map[string]string, len(origPaths))

	rootFiles, err := listDir(ctx, rootCID)
	if err != nil {
		return pathToFID, pathToSize, pathToParent, false, "", err
	}

	entryByRel := make(map[string]p115.CloudFile, len(rootFiles))
	parentByRel := make(map[string]string, len(rootFiles))
	dirCID := make(map[string]string, 64)
	rootChildren := make(map[string]bool, len(rootFiles))
	for _, f := range rootFiles {
		entryByRel[f.Name] = f
		parentByRel[f.Name] = rootCID
		rootChildren[f.Name] = true
		if f.IsDir && f.FID != "" {
			dirCID[f.Name] = f.FID
		}
	}

	stripPrefix := detectPlanWrapperPrefix(origPaths, rootChildren)

	normToRel := make(map[string]string, len(origPaths))
	neededDirSet := make(map[string]bool)
	for _, raw := range origPaths {
		norm := strings.Trim(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "/")
		if norm == "" {
			continue
		}
		if _, seen := normToRel[norm]; seen {
			continue
		}
		rel := norm
		if stripPrefix != "" {
			rel = strings.TrimPrefix(norm, stripPrefix)
		}
		normToRel[norm] = rel
		parts := strings.Split(rel, "/")
		for depth := 1; depth < len(parts); depth++ {
			neededDirSet[strings.Join(parts[:depth], "/")] = true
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

	const maxDirs = 300
	visited := 0
	truncated := false
	truncReason := ""
	for _, dir := range neededDirs {
		if ctx.Err() != nil {
			return pathToFID, pathToSize, pathToParent, truncated, truncReason, ctx.Err()
		}
		cid := dirCID[dir]
		if cid == "" {
			continue
		}
		if visited >= maxDirs {
			truncated = true
			truncReason = fmt.Sprintf("方案涉及的子目录超过单次 %d 个安全上限，已匹配前 %d 个目录内的条目", maxDirs, maxDirs)
			break
		}
		visited++
		children, listErr := listDir(ctx, cid)
		if listErr != nil {
			if ctx.Err() != nil {
				return pathToFID, pathToSize, pathToParent, truncated, truncReason, ctx.Err()
			}
			truncated = true
			truncReason = fmt.Sprintf("匹配深层目录时暂停（已扫描 %d 个目录）：%v", visited, listErr)
			break
		}
		for _, f := range children {
			childRel := dir + "/" + f.Name
			entryByRel[childRel] = f
			parentByRel[childRel] = cid
			if f.IsDir && f.FID != "" {
				dirCID[childRel] = f.FID
			}
		}
	}

	for norm, rel := range normToRel {
		if f, ok := entryByRel[rel]; ok && f.FID != "" {
			pathToFID[norm] = f.FID
			if f.Size > 0 {
				pathToSize[norm] = f.Size
			}
			if p := parentByRel[rel]; p != "" {
				pathToParent[norm] = p
			}
		}
	}

	return pathToFID, pathToSize, pathToParent, truncated, truncReason, nil
}

func (s *Server) convertPlanDocToWorkbench(ctx context.Context, doc plan.PlanDocument, chosenRootCID string) ([]WorkbenchPlanItem, string, bool, string, int, error) {
	// Prefer the plan's own RootCID so pulling a plan exported from another folder matches the right 115 tree.
	rootCID := strings.TrimSpace(doc.RootCID)
	if rootCID == "" {
		rootCID = strings.TrimSpace(chosenRootCID)
	}
	if rootCID == "" {
		s.mu.RLock()
		rootCID = strings.TrimSpace(s.p115.CloudRootCID)
		s.mu.RUnlock()
	}
	if rootCID == "" {
		rootCID = "0"
	}

	const previewCap = 2000
	previewLimit := len(doc.Items)
	if previewLimit > previewCap {
		previewLimit = previewCap
	}

	// Bind exact relPath -> FID/parentCID (targeted lookup for cloud-exported/txt plans)
	// and FID -> real parentCID (when items already carry FIDs without ParentCID).
	pathToFID := make(map[string]string)
	pathToSize := make(map[string]int64)
	pathToParent := make(map[string]string)
	fidToParent := make(map[string]string)
	truncated := false
	truncReason := ""
	var lookupPaths []string
	needParentWalk := false
	for _, it := range doc.Items[:previewLimit] {
		if strings.TrimSpace(it.FID) == "" {
			if p := strings.Trim(strings.ReplaceAll(strings.TrimSpace(it.OriginalPath), "\\", "/"), "/"); p != "" {
				lookupPaths = append(lookupPaths, p)
			}
		} else if strings.TrimSpace(it.ParentCID) == "" {
			needParentWalk = true
		}
	}
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client != nil {
		if len(lookupPaths) > 0 {
			p2f, p2s, p2p, tr, trReason, resolveErr := resolvePlanPathsOn115(
				ctx,
				func(c context.Context, dirCID string) ([]p115.CloudFile, error) {
					return s.listAll115DirItems(c, client, dirCID)
				},
				rootCID,
				lookupPaths,
			)
			if resolveErr != nil && len(p2f) == 0 {
				return nil, rootCID, truncated, truncReason, 0, fmt.Errorf("遍历 115 源目录（CID %s）失败，无法匹配方案文件：%w", rootCID, resolveErr)
			}
			pathToFID = p2f
			pathToSize = p2s
			pathToParent = p2p
			if tr {
				truncated = true
				truncReason = trReason
			}
		}
		if needParentWalk {
			_, _, f2p, tr, trReason, _ := s.walk115Tree(ctx, client, rootCID, 4)
			fidToParent = f2p
			if tr && !truncated {
				truncated = true
				truncReason = trReason
			}
		}
	}

	unmatched := 0
	out := make([]WorkbenchPlanItem, 0, previewLimit)
	for _, it := range doc.Items {
		if len(out) >= previewCap {
			truncated = true
			if truncReason == "" {
				truncReason = fmt.Sprintf("方案包含 %d 项，已按单次 %d 项安全上限截断预览", len(doc.Items), previewCap)
			} else {
				truncReason = fmt.Sprintf("方案包含 %d 项，已按单次 %d 项安全上限截断预览；%s", len(doc.Items), previewCap, truncReason)
			}
			break
		}
		targetDir, err := plan.SanitizeRelPath(it.TargetDir)
		if err != nil {
			return nil, rootCID, truncated, truncReason, unmatched, err
		}
		origPath := strings.Trim(strings.ReplaceAll(strings.TrimSpace(it.OriginalPath), "\\", "/"), "/")
		origName := path.Base(origPath)
		if origName == "." || origName == "/" {
			origName = origPath
		}
		targetName := strings.TrimSpace(it.TargetName)
		if targetName == "" {
			targetName = origName
		}
		targetName = archive.SafeTruncateFilename(targetName, archive.DefaultMaxFilenameBytes)
		if err := plan.ValidateBasename(targetName); err != nil {
			return nil, rootCID, truncated, truncReason, unmatched, err
		}

		fid := strings.TrimSpace(it.FID)
		srcCID := strings.TrimSpace(it.ParentCID)
		if srcCID == "" {
			srcCID = rootCID
		}
		if fid == "" {
			if matched, ok := pathToFID[origPath]; ok && matched != "" {
				fid = matched
				if p, hasP := pathToParent[origPath]; hasP && p != "" {
					srcCID = p
				}
			}
		} else if p, hasP := fidToParent[fid]; hasP && p != "" {
			srcCID = p
		}

		kind := archive.BundleSingleVideo
		if it.IsDir {
			kind = archive.BundleMixed
		}
		selected := it.Action != "skip"
		reason := it.Reason
		if fid == "" {
			unmatched++
			if selected {
				reason = "在当前 115 源目录中未找到此文件（请确认源目录是否选对，已自动跳过）"
				selected = false
			}
		}

		actType := "move"
		switch strings.ToLower(strings.TrimSpace(it.Action)) {
		case "trash":
			actType = "trash"
		case "delete":
			actType = "delete"
		}
		out = append(out, WorkbenchPlanItem{
			FID:          fid,
			CID:          fid,
			SourceCID:    srcCID,
			IsDir:        it.IsDir,
			OriginalPath: origPath,
			OriginalName: origName,
			ProposedName: targetName,
			Size:         pathToSize[origPath],
			BundleKind:   kind,
			Atomic:       it.IsDir,
			ActionType:   actType,
			Category:     "AI 方案",
			TargetSubdir: targetDir,
			Reason:       reason,
			Selected:     selected,
		})
	}
	return out, rootCID, truncated, truncReason, unmatched, nil
}

func (s *Server) handleImportPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Payload string `json:"payload"`
		RootCID string `json:"root_cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	var doc plan.PlanDocument
	if err := plan.Decode(req.Payload, &doc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "解码执行方案失败：" + err.Error()})
		return
	}
	var items []WorkbenchPlanItem
	rootCID := strings.TrimSpace(req.RootCID)
	var truncated bool
	var truncReason string
	var unmatched int
	if len(doc.Items) > 0 || doc.RulePatch == nil || doc.RulePatch.IsEmpty() {
		var err error
		items, rootCID, truncated, truncReason, unmatched, err = s.convertPlanDocToWorkbench(r.Context(), doc, req.RootCID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("已导入执行方案（共 %d 项，未匹配 %d 项，含规则补丁=%v，根目录 CID %s）", len(items), unmatched, doc.RulePatch != nil && !doc.RulePatch.IsEmpty(), rootCID))
	s.bus.Publish(events.Event{Type: "plan_imported", Topic: "workbench", Message: fmt.Sprintf("已导入 %d 项整理方案", len(items))})
	resp := map[string]any{
		"ok":              true,
		"source_cid":      rootCID,
		"summary":         doc.Summary,
		"truncated":       truncated,
		"truncate_reason": truncReason,
		"unmatched_count": unmatched,
		"items":           items,
	}
	if doc.RulePatch != nil && !doc.RulePatch.IsEmpty() {
		resp["rule_patch"] = doc.RulePatch
	}
	writeJSON(w, http.StatusOK, resp)
}

func escapeGitHubPath(rel string) string {
	parts := strings.Split(strings.Trim(rel, "/"), "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func (s *Server) gitHTTPClient(ctx context.Context, timeout time.Duration) *http.Client {
	cfg, _ := s.loadGitPlanConfig(ctx)
	return buildProxyHTTPClient(cfg.EffectiveProxyURL, timeout)
}

func parseGitHubErrorMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && strings.TrimSpace(e.Message) != "" {
		return ": " + strings.TrimSpace(e.Message)
	}
	return ""
}

func (s *Server) githubAPIRequest(ctx context.Context, apiURL, token, accept string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "Loom-NAS-Client/1.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	hc := s.gitHTTPClient(ctx, 25*time.Second)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API HTTP %d%s", resp.StatusCode, parseGitHubErrorMessage(body))
	}
	return body, nil
}

type githubContentEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

func (s *Server) listGitHubDirEntries(ctx context.Context, repo, branch, dir, token string) ([]githubContentEntry, bool, error) {
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/contents/%s?ref=%s", repo, escapeGitHubPath(dir), url.QueryEscape(branch))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Loom-NAS-Client/1.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	hc := s.gitHTTPClient(ctx, 25*time.Second)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, false, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}
	var entries []githubContentEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, false, fmt.Errorf("解析 Git 仓库目录失败")
	}
	return entries, false, nil
}

func isPlanFileName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".loom.plan") || strings.HasSuffix(lower, ".plan.txt") || strings.HasSuffix(lower, ".json")
}

func isTreeFileName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".loom.tree") || strings.HasSuffix(lower, ".tree.txt") || strings.HasSuffix(lower, ".txt") || strings.HasSuffix(lower, ".json")
}

func isDeletableGitPlanFile(relPath, plansDir, treesDir string) bool {
	clean, err := plan.SanitizeRelPath(relPath)
	if err != nil || clean == "" {
		return false
	}
	base := path.Base(clean)
	if base == "" || strings.HasPrefix(base, ".") {
		return false
	}
	pd := strings.Trim(strings.TrimSpace(plansDir), "/")
	if pd == "" {
		pd = "plans"
	}
	td := strings.Trim(strings.TrimSpace(treesDir), "/")
	if td == "" {
		td = "trees"
	}
	if strings.HasPrefix(clean, pd+"/") && isPlanFileName(base) {
		return true
	}
	if strings.HasPrefix(clean, td+"/") && isTreeFileName(base) {
		return true
	}
	return false
}

func (s *Server) handleGitPlanList(w http.ResponseWriter, r *http.Request) {
	cfg, token := s.loadGitPlanConfig(r.Context())
	if cfg.Repo == "" || !strings.Contains(cfg.Repo, "/") {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 Git 方案仓库（如 zaiwuli/loom-plans）"})
		return
	}
	planEntries, plansMissing, err := s.listGitHubDirEntries(r.Context(), cfg.Repo, cfg.Branch, cfg.PlansDir, token)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "读取 Git 仓库方案列表失败：" + err.Error()})
		return
	}
	treeEntries, treesMissing, treeErr := s.listGitHubDirEntries(r.Context(), cfg.Repo, cfg.Branch, cfg.TreesDir, token)
	if treeErr != nil && !plansMissing {
		// Non-fatal for plans list, but log warning.
		s.store.AppendLog(r.Context(), "workbench", "warn", fmt.Sprintf("读取 Git 仓库目录树列表失败（%s）：%v", cfg.TreesDir, treeErr))
	} else if treeErr != nil && plansMissing {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "读取 Git 仓库目录失败：" + treeErr.Error()})
		return
	}
	if plansMissing && treesMissing {
		// Repo or branch may be inaccessible (e.g. private repo without token)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"repo":      cfg.Repo,
			"branch":    cfg.Branch,
			"plans_dir": cfg.PlansDir,
			"trees_dir": cfg.TreesDir,
			"files":     []map[string]any{},
			"trees":     []map[string]any{},
		})
		return
	}

	files := make([]map[string]any, 0, len(planEntries))
	for _, e := range planEntries {
		if e.Type != "file" || !isPlanFileName(e.Name) {
			continue
		}
		files = append(files, map[string]any{"name": e.Name, "path": e.Path, "size": e.Size})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i]["name"].(string) > files[j]["name"].(string)
	})

	trees := make([]map[string]any, 0, len(treeEntries))
	for _, e := range treeEntries {
		if e.Type != "file" || !isTreeFileName(e.Name) {
			continue
		}
		trees = append(trees, map[string]any{"name": e.Name, "path": e.Path, "size": e.Size})
	}
	sort.Slice(trees, func(i, j int) bool {
		return trees[i]["name"].(string) > trees[j]["name"].(string)
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"repo":      cfg.Repo,
		"branch":    cfg.Branch,
		"plans_dir": cfg.PlansDir,
		"trees_dir": cfg.TreesDir,
		"files":     files,
		"trees":     trees,
	})
}

func (s *Server) handleGitPlanPull(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		RootCID string `json:"root_cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	relPath, err := plan.SanitizeRelPath(req.Path)
	if err != nil || relPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的仓库文件路径"})
		return
	}
	cfg, token := s.loadGitPlanConfig(r.Context())
	if cfg.Repo == "" {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 Git 方案仓库"})
		return
	}
	// Use raw media type so files > 1MB work cleanly without base64 truncation.
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/contents/%s?ref=%s", cfg.Repo, escapeGitHubPath(relPath), url.QueryEscape(cfg.Branch))
	raw, err := s.githubAPIRequest(r.Context(), apiURL, token, "application/vnd.github.raw+json")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "拉取 Git 方案失败：" + err.Error()})
		return
	}
	var doc plan.PlanDocument
	if err := plan.Decode(string(raw), &doc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "解码执行方案失败：" + err.Error()})
		return
	}
	var items []WorkbenchPlanItem
	rootCID := strings.TrimSpace(req.RootCID)
	var truncated bool
	var truncReason string
	var unmatched int
	if len(doc.Items) > 0 || doc.RulePatch == nil || doc.RulePatch.IsEmpty() {
		var err error
		items, rootCID, truncated, truncReason, unmatched, err = s.convertPlanDocToWorkbench(r.Context(), doc, req.RootCID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("已从 Git 拉取方案 %s（共 %d 项，未匹配 %d 项，含规则补丁=%v）", relPath, len(items), unmatched, doc.RulePatch != nil && !doc.RulePatch.IsEmpty()))
	resp := map[string]any{
		"ok":              true,
		"source_cid":      rootCID,
		"summary":         doc.Summary,
		"truncated":       truncated,
		"truncate_reason": truncReason,
		"unmatched_count": unmatched,
		"items":           items,
	}
	if doc.RulePatch != nil && !doc.RulePatch.IsEmpty() {
		resp["rule_patch"] = doc.RulePatch
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleApplyRulePatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RulePatch *archive.RulePatch `json:"rule_patch"`
		Payload   string             `json:"payload"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	var patch archive.RulePatch
	if req.RulePatch != nil && !req.RulePatch.IsEmpty() {
		patch = *req.RulePatch
	} else if strings.TrimSpace(req.Payload) != "" {
		// Accept either a PlanDocument containing rule_patch or a standalone RulePatch (plain JSON or LOOM1:).
		var doc plan.PlanDocument
		if err := plan.Decode(req.Payload, &doc); err == nil && doc.RulePatch != nil && !doc.RulePatch.IsEmpty() {
			patch = *doc.RulePatch
		} else {
			if err := plan.Decode(req.Payload, &patch); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "解码分类与规则补丁失败：" + err.Error()})
				return
			}
		}
	}
	if patch.IsEmpty() {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未包含有效的分类或规则补充内容"})
		return
	}

	cfg, err := s.store.LoadRules(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	res := archive.MergeRulePatch(&cfg, patch)
	if err := s.store.SaveRules(r.Context(), cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	msg := fmt.Sprintf("已合并分类与规则补丁：新增分类 %d、更新分类 %d、新增子规则 %d、关键词 %d、清洗前缀 %d、正则 %d",
		res.AddedCategories, res.UpdatedCategories, res.AddedSubRules, res.AddedKeywords, res.AddedPrefixes, res.AddedRegexes)
	s.store.AppendLog(r.Context(), "rules", "info", msg)
	s.bus.Publish(events.Event{Type: "rules_updated", Topic: "rules", Message: msg})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"rules":   cfg,
		"result":  res,
		"message": msg,
	})
}

func (s *Server) githubAPIPutFile(ctx context.Context, repo, branch, relPath, token, message string, content []byte) (string, error) {
	if strings.TrimSpace(token) == "" {
		return "", fmt.Errorf("一键推送到 Git 仓库需要配置具备写入权限（Contents: Read and write）的 GitHub Token")
	}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/contents/%s", repo, escapeGitHubPath(relPath))

	// Check if file already exists to obtain its SHA for update.
	existingSHA := ""
	if getRaw, err := s.githubAPIRequest(ctx, apiURL+"?ref="+url.QueryEscape(branch), token, "application/vnd.github+json"); err == nil {
		var meta struct {
			SHA string `json:"sha"`
		}
		if json.Unmarshal(getRaw, &meta) == nil {
			existingSHA = meta.SHA
		}
	}

	payload := map[string]any{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"branch":  branch,
	}
	if existingSHA != "" {
		payload["sha"] = existingSHA
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, apiURL, bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Loom-NAS-Client/1.0")
	req.Header.Set("Authorization", "Bearer "+token)

	hc := s.gitHTTPClient(ctx, 35*time.Second)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return "", fmt.Errorf("GitHub 拒绝写入（HTTP %d%s），请确认 Token 已开启该仓库的 Contents 读写权限", resp.StatusCode, parseGitHubErrorMessage(respBytes))
		}
		return "", fmt.Errorf("推送到 GitHub 失败（HTTP %d%s）", resp.StatusCode, parseGitHubErrorMessage(respBytes))
	}
	var out struct {
		Content struct {
			HTMLURL string `json:"html_url"`
		} `json:"content"`
	}
	_ = json.Unmarshal(respBytes, &out)
	return out.Content.HTMLURL, nil
}

func (s *Server) collectCloudFullNodes(ctx context.Context, client *p115.Client, cid string) ([]plan.TreeNode, int, error) {
	if !s.exportDirMu.TryLock() {
		return nil, http.StatusConflict, fmt.Errorf("已有云端目录树导出任务正在进行中，115 同账号一次只允许运行一个导出任务，请稍候")
	}
	defer s.exportDirMu.Unlock()

	if err := s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
		return nil, http.StatusBadGateway, err
	}
	exportID, err := client.ExportDirStart(ctx, cid, 0)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("提交 115 云端导出目录树失败：%w", err)
	}

	pollDelays := []time.Duration{2 * time.Second, 2 * time.Second, 3 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second}
	deadline := time.Now().Add(120 * time.Second)
	var finalStatus p115.ExportDirResult
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		delay := pollDelays[len(pollDelays)-1]
		if attempt < len(pollDelays) {
			delay = pollDelays[attempt]
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, http.StatusRequestTimeout, fmt.Errorf("导出请求已取消")
		case <-timer.C:
		}
		if err := s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
			return nil, http.StatusBadGateway, err
		}
		st, err := client.ExportDirStatus(ctx, exportID)
		if err != nil {
			return nil, http.StatusBadGateway, fmt.Errorf("查询 115 云端导出状态失败：%w", err)
		}
		if st.Done && st.PickCode != "" {
			finalStatus = st
			break
		}
	}
	if !finalStatus.Done || finalStatus.PickCode == "" {
		return nil, http.StatusGatewayTimeout, fmt.Errorf("115 云端生成目录树超时，请稍后重试或改用指定层级导出")
	}

	defer func() {
		if finalStatus.FileID == "" {
			return
		}
		delCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if gerr := s.gateway.Acquire(delCtx, p115.P2Background); gerr != nil {
			s.store.AppendLog(delCtx, "workbench", "warn", fmt.Sprintf("清理 115 根目录临时导出文件失败（等待限流超时，file_id=%s）：%v", finalStatus.FileID, gerr))
			return
		}
		if derr := client.BatchDelete(delCtx, "0", []string{finalStatus.FileID}); derr != nil {
			s.store.AppendLog(delCtx, "workbench", "warn", fmt.Sprintf("清理 115 根目录临时导出文件失败（file_id=%s）：%v", finalStatus.FileID, derr))
		}
	}()

	if err := s.gateway.Acquire(ctx, p115.P0Interactive); err != nil {
		return nil, http.StatusBadGateway, err
	}
	dlInfo, err := client.DownloadURL(ctx, finalStatus.PickCode)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("获取云端目录树下载链接失败：%w", err)
	}
	rawBytes, err := client.DownloadFileBytes(ctx, dlInfo, 32*1024*1024)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("下载云端目录树文件失败：%w", err)
	}
	text := plan.DecodeTextBytes(rawBytes)
	nodes := plan.StripSingleRoot(plan.Parse115TextTree(text))
	return nodes, http.StatusOK, nil
}

func (s *Server) handleGitPushTree(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CID      string `json:"cid"`
		MaxDepth *int   `json:"max_depth"`
		Mode     string `json:"mode"` // "cloud_full" | "walk"
		Text     string `json:"text"` // optional external .txt tree content
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	cfg, token := s.loadGitPlanConfig(r.Context())
	if cfg.Repo == "" || !strings.Contains(cfg.Repo, "/") {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 Git 方案仓库（如 zaiwuli/loom-plans）"})
		return
	}
	if token == "" {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "一键推送到仓库需要配置具备写入权限的 GitHub Token"})
		return
	}

	var nodes []plan.TreeNode
	var sourceTag string
	var filename string
	truncated := false
	truncReason := ""
	cid := strings.TrimSpace(req.CID)

	if strings.TrimSpace(req.Text) != "" {
		nodes = plan.Parse115TextTree(req.Text)
		if len(nodes) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未解析到有效的目录树内容"})
			return
		}
		sourceTag = "external_txt"
		filename = fmt.Sprintf("tree_%s.loom.tree", time.Now().Format("20060102_150405"))
	} else {
		s.mu.RLock()
		client := s.client
		rootCID := s.p115.CloudRootCID
		s.mu.RUnlock()
		if client == nil {
			writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
			return
		}
		if cid == "" {
			cid = strings.TrimSpace(rootCID)
		}
		if cid == "" {
			cid = "0"
		}
		mode := strings.ToLower(strings.TrimSpace(req.Mode))
		if mode == "cloud_full" || (mode == "" && req.MaxDepth != nil && *req.MaxDepth == 0) {
			var status int
			var err error
			nodes, status, err = s.collectCloudFullNodes(r.Context(), client, cid)
			if err != nil {
				s.store.AppendLog(r.Context(), "workbench", "warn", fmt.Sprintf("一键推送目录树失败（CID %s）：%v", cid, err))
				writeJSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			sourceTag = "loom_115_cloud_export"
			filename = fmt.Sprintf("loom_full_%s_%s.loom.tree", cid, time.Now().Format("20060102_150405"))
		} else {
			maxDepth := 3
			if req.MaxDepth != nil && *req.MaxDepth >= 1 && *req.MaxDepth <= 5 {
				maxDepth = *req.MaxDepth
			}
			var err error
			nodes, _, _, truncated, truncReason, err = s.walk115Tree(r.Context(), client, cid, maxDepth)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
				return
			}
			sourceTag = "loom_115"
			filename = fmt.Sprintf("loom_%s_%s.loom.tree", cid, time.Now().Format("20060102_150405"))
		}
	}

	var rulesSnap *archive.RuleConfig
	if rc, rerr := s.store.LoadRules(r.Context()); rerr == nil {
		rulesSnap = &rc
	}
	encoded, err := plan.Encode(plan.TreeExport{
		Version:       1,
		RootCID:       cid,
		Source:        sourceTag,
		RulesSnapshot: rulesSnap,
		Nodes:         nodes,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	treesDir := strings.Trim(strings.TrimSpace(cfg.TreesDir), "/")
	if treesDir == "" {
		treesDir = "trees"
	}
	relPath := treesDir + "/" + filename
	commitMsg := fmt.Sprintf("chore(tree): upload %s (%d nodes)", filename, len(nodes))
	htmlURL, err := s.githubAPIPutFile(r.Context(), cfg.Repo, cfg.Branch, relPath, token, commitMsg, []byte(encoded))
	if err != nil {
		s.store.AppendLog(r.Context(), "workbench", "warn", fmt.Sprintf("推送目录树至 Git 仓库失败（%s）：%v", relPath, err))
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}

	s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("已一键推送目录清单至 Git 仓库：%s/%s（共 %d 项）", cfg.Repo, relPath, len(nodes)))
	aiPrompt := fmt.Sprintf("请完整阅读仓库 %s 中的 %s（禁止抽样），严格按照 PROMPT.md 完成语义分类、同名散装建夹，并生成整理方案与分类/规则补充（rule_patch）推送到 %s/ 目录。", cfg.Repo, relPath, strings.Trim(cfg.PlansDir, "/"))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"repo":            cfg.Repo,
		"branch":          cfg.Branch,
		"path":            relPath,
		"filename":        filename,
		"count":           len(nodes),
		"truncated":       truncated,
		"truncate_reason": truncReason,
		"html_url":        htmlURL,
		"ai_prompt":       aiPrompt,
	})
}

func (s *Server) githubAPIDeleteFile(ctx context.Context, repo, branch, relPath, sha, token, message string) (bool, error) {
	if strings.TrimSpace(token) == "" {
		return false, fmt.Errorf("删除 Git 仓库文件需要配置具备写入权限（Contents: Read and write）的 GitHub Token")
	}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/contents/%s", repo, escapeGitHubPath(relPath))
	if strings.TrimSpace(sha) == "" {
		getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"?ref="+url.QueryEscape(branch), nil)
		if err != nil {
			return false, err
		}
		getReq.Header.Set("Accept", "application/vnd.github+json")
		getReq.Header.Set("User-Agent", "Loom-NAS-Client/1.0")
		getReq.Header.Set("Authorization", "Bearer "+token)
		hc := s.gitHTTPClient(ctx, 25*time.Second)
		getResp, err := hc.Do(getReq)
		if err != nil {
			return false, err
		}
		getRaw, _ := io.ReadAll(io.LimitReader(getResp.Body, 2*1024*1024))
		getResp.Body.Close()
		if getResp.StatusCode == http.StatusNotFound {
			return false, nil
		}
		if getResp.StatusCode != http.StatusOK {
			if getResp.StatusCode == http.StatusUnauthorized || getResp.StatusCode == http.StatusForbidden {
				return false, fmt.Errorf("GitHub 拒绝访问（HTTP %d），请确认 Token 具备该仓库 Contents 读写权限", getResp.StatusCode)
			}
			return false, fmt.Errorf("查询文件 SHA 失败（HTTP %d）", getResp.StatusCode)
		}
		var meta struct {
			SHA string `json:"sha"`
		}
		if err := json.Unmarshal(getRaw, &meta); err != nil || meta.SHA == "" {
			return false, fmt.Errorf("解析文件 SHA 失败")
		}
		sha = meta.SHA
	}

	payload, err := json.Marshal(map[string]any{
		"message": message,
		"sha":     sha,
		"branch":  branch,
	})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, apiURL, bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Loom-NAS-Client/1.0")
	req.Header.Set("Authorization", "Bearer "+token)
	hc := s.gitHTTPClient(ctx, 30*time.Second)
	resp, err := hc.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	delBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return false, fmt.Errorf("GitHub 拒绝删除（HTTP %d%s），请确认 Token 已开启该仓库的 Contents 读写权限", resp.StatusCode, parseGitHubErrorMessage(delBody))
		}
		return false, fmt.Errorf("删除 Git 文件失败（HTTP %d%s）", resp.StatusCode, parseGitHubErrorMessage(delBody))
	}
	return true, nil
}

func (s *Server) handleGitDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths    []string `json:"paths"`
		ClearAll bool     `json:"clear_all"`
		Scope    string   `json:"scope"` // all | plans | trees
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	cfg, token := s.loadGitPlanConfig(r.Context())
	if cfg.Repo == "" || !strings.Contains(cfg.Repo, "/") {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 Git 方案仓库（如 zaiwuli/loom-plans）"})
		return
	}
	if token == "" {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "清理 Git 仓库文件需要配置具备写入权限（Contents: Read and write）的 GitHub Token"})
		return
	}

	type targetFile struct {
		path string
		sha  string
	}
	seen := map[string]bool{}
	targets := make([]targetFile, 0, len(req.Paths))

	if req.ClearAll {
		scope := strings.ToLower(strings.TrimSpace(req.Scope))
		if scope == "" {
			scope = "all"
		}
		if scope == "all" || scope == "plans" {
			entries, _, err := s.listGitHubDirEntries(r.Context(), cfg.Repo, cfg.Branch, cfg.PlansDir, token)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": "读取 plans 目录失败：" + err.Error()})
				return
			}
			for _, e := range entries {
				if e.Type == "file" && isDeletableGitPlanFile(e.Path, cfg.PlansDir, cfg.TreesDir) && !seen[e.Path] {
					seen[e.Path] = true
					targets = append(targets, targetFile{path: e.Path, sha: e.SHA})
				}
			}
		}
		if scope == "all" || scope == "trees" {
			entries, _, err := s.listGitHubDirEntries(r.Context(), cfg.Repo, cfg.Branch, cfg.TreesDir, token)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": "读取 trees 目录失败：" + err.Error()})
				return
			}
			for _, e := range entries {
				if e.Type == "file" && isDeletableGitPlanFile(e.Path, cfg.PlansDir, cfg.TreesDir) && !seen[e.Path] {
					seen[e.Path] = true
					targets = append(targets, targetFile{path: e.Path, sha: e.SHA})
				}
			}
		}
	} else {
		for _, p := range req.Paths {
			clean, err := plan.SanitizeRelPath(p)
			if err != nil || !isDeletableGitPlanFile(clean, cfg.PlansDir, cfg.TreesDir) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("不允许删除该路径（仅支持清理 %s/ 和 %s/ 下的清单与方案文件）：%s", cfg.PlansDir, cfg.TreesDir, p)})
				return
			}
			if !seen[clean] {
				seen[clean] = true
				targets = append(targets, targetFile{path: clean})
			}
		}
	}

	deletedPaths := make([]string, 0, len(targets))
	errs := make([]string, 0)
	for _, tf := range targets {
		msg := fmt.Sprintf("chore(clean): remove %s", path.Base(tf.path))
		removed, err := s.githubAPIDeleteFile(r.Context(), cfg.Repo, cfg.Branch, tf.path, tf.sha, token, msg)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", tf.path, err))
			continue
		}
		if removed {
			deletedPaths = append(deletedPaths, tf.path)
		}
	}

	if len(deletedPaths) > 0 {
		s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("已清理 Git 仓库文件 %d 个（失败 %d 个）：%s", len(deletedPaths), len(errs), strings.Join(deletedPaths, ", ")))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            len(errs) == 0,
		"deleted":       len(deletedPaths),
		"failed":        len(errs),
		"deleted_paths": deletedPaths,
		"errors":        errs,
	})
}
