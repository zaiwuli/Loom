package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

const (
	maxExtractScanItems      = 400
	maxZipPeekEntries        = 500
	localMonitorPollInterval = 90 * time.Second
	localMonitorMinAge       = 45 * time.Second
	localMonitorMaxTracked   = 5000
	localMonitorMaxPerTick   = 2
)

type ExtractScanItem struct {
	ID            string            `json:"id"`
	Mode          string            `json:"mode"` // cloud_115 | local
	Name          string            `json:"name"`
	RelPath       string            `json:"rel_path"`
	Size          int64             `json:"size"`
	Pickcode      string            `json:"pickcode,omitempty"`
	CID           string            `json:"cid,omitempty"`
	LocalPath     string            `json:"local_path,omitempty"`
	VolumeCount   int               `json:"volume_count"`
	MissingReason string            `json:"missing_reason,omitempty"`
	Route         extract.RouteKind `json:"route"`
	RouteReason   string            `json:"route_reason"`
	CanPeekZip    bool              `json:"can_peek_zip"`
}

func (s *Server) handleExtractScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode     string `json:"mode"` // cloud_115 | local
		Target   string `json:"target"`
		MaxDepth int    `json:"max_depth"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode != "local" {
		mode = "cloud_115"
	}
	depth := req.MaxDepth
	if depth <= 0 || depth > 6 {
		depth = 4
	}
	target := strings.TrimSpace(req.Target)

	if mode == "local" {
		s.handleExtractScanLocal(w, r, target, depth)
		return
	}
	s.handleExtractScanCloud(w, r, target, depth)
}

func (s *Server) handleExtractScanCloud(w http.ResponseWriter, r *http.Request, targetCID string, maxDepth int) {
	s.mu.RLock()
	client := s.client
	defaultRoot := s.p115.OfflineCID
	if strings.TrimSpace(defaultRoot) == "" {
		defaultRoot = s.p115.CloudRootCID
	}
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置并保存 115 Cookie"})
		return
	}
	if targetCID == "" {
		targetCID = strings.TrimSpace(defaultRoot)
	}
	if targetCID == "" {
		targetCID = "0"
	}

	unpackCfg := s.loadUnpackConfig(r.Context())
	type walkNode struct {
		cid   string
		rel   string
		depth int
	}
	queue := []walkNode{{cid: targetCID, rel: "", depth: 0}}
	visited := map[string]bool{targetCID: true}
	items := make([]ExtractScanItem, 0, 32)
	truncated := false

	for len(queue) > 0 && len(items) < maxExtractScanItems {
		cur := queue[0]
		queue = queue[1:]

		var dirFiles []p115.CloudFile
		offset := 0
		for pageNum := 0; pageNum < 10; pageNum++ {
			if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err != nil {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
				return
			}
			page, err := client.Files(r.Context(), cur.cid, offset)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
				return
			}
			dirFiles = append(dirFiles, page.Files...)
			if page.NextOffset == nil || *page.NextOffset <= offset {
				break
			}
			offset = *page.NextOffset
		}

		siblings := make([]string, 0, len(dirFiles))
		for _, f := range dirFiles {
			if !f.IsDir {
				siblings = append(siblings, f.Name)
			}
		}

		for _, f := range dirFiles {
			if f.IsDir {
				if cur.depth < maxDepth && f.FID != "" && !visited[f.FID] {
					visited[f.FID] = true
					nextRel := f.Name
					if cur.rel != "" {
						nextRel = cur.rel + "/" + f.Name
					}
					queue = append(queue, walkNode{cid: f.FID, rel: nextRel, depth: cur.depth + 1})
				}
				continue
			}
			if !extract.IsArchiveExt(f.Name) || !extract.IsPrimaryArchiveName(f.Name) {
				continue
			}
			isSplit, missing := checkCloudSplitVolume(f.Name, siblings)
			volCount := 1
			if isSplit {
				volCount = countCloudVolumeMembers(f.Name, siblings)
			}
			dec := extract.DecideRoute(extract.RouteInput{
				Filename:            f.Name,
				SizeBytes:           f.Size,
				IsSplitVolume:       isSplit,
				MissingVolumeReason: missing,
				PasswordCandidates:  len(unpackCfg.Passwords),
				HasDirectURL:        f.Pickcode != "",
			})
			relPath := f.Name
			if cur.rel != "" {
				relPath = cur.rel + "/" + f.Name
			}
			items = append(items, ExtractScanItem{
				ID:            "cloud_" + f.Pickcode,
				Mode:          "cloud_115",
				Name:          f.Name,
				RelPath:       relPath,
				Size:          f.Size,
				Pickcode:      f.Pickcode,
				CID:           cur.cid,
				VolumeCount:   volCount,
				MissingReason: missing,
				Route:         dec.Route,
				RouteReason:   dec.Reason,
				CanPeekZip:    strings.EqualFold(filepath.Ext(f.Name), ".zip") && f.Pickcode != "",
			})
			if len(items) >= maxExtractScanItems {
				truncated = true
				break
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mode":      "cloud_115",
		"target":    targetCID,
		"items":     items,
		"truncated": truncated,
	})
}

func countCloudVolumeMembers(primaryName string, siblings []string) int {
	if m := rePartRar.FindStringSubmatch(primaryName); len(m) == 3 {
		base := strings.ToLower(m[1])
		cnt := 0
		for _, s := range siblings {
			if sm := rePartRar.FindStringSubmatch(s); len(sm) == 3 && strings.ToLower(sm[1]) == base {
				cnt++
			}
		}
		if cnt > 0 {
			return cnt
		}
	}
	if m := reNumVol.FindStringSubmatch(primaryName); len(m) == 3 {
		base := strings.ToLower(m[1])
		cnt := 0
		for _, s := range siblings {
			if sm := reNumVol.FindStringSubmatch(s); len(sm) == 3 && strings.ToLower(sm[1]) == base {
				cnt++
			}
		}
		if cnt > 0 {
			return cnt
		}
	}
	return 1
}

func (s *Server) handleExtractScanLocal(w http.ResponseWriter, r *http.Request, rawTarget string, maxDepth int) {
	roots := s.allowedLocalRoots(r.Context())
	if rawTarget == "" {
		for _, rt := range roots {
			if rt.Exists {
				rawTarget = rt.Path
				break
			}
		}
	}
	realTarget, matchedRoot, rootReal, err := resolveSafeLocalDir(rawTarget, roots)
	if err != nil {
		status := http.StatusForbidden
		if strings.Contains(err.Error(), "不存在") || strings.Contains(err.Error(), "尚未挂载") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}

	items, truncated := scanLocalArchives(realTarget, matchedRoot.Path, rootReal, maxDepth)
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":      "local",
		"target":    rawTarget,
		"items":     items,
		"truncated": truncated,
	})
}

func scanLocalArchives(realTarget, displayRoot, rootReal string, maxDepth int) ([]ExtractScanItem, bool) {
	items := make([]ExtractScanItem, 0, 32)
	truncated := false
	baseDepth := strings.Count(filepath.Clean(realTarget), string(os.PathSeparator))

	_ = filepath.WalkDir(realTarget, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if len(items) >= maxExtractScanItems {
			truncated = true
			return filepath.SkipAll
		}
		name := d.Name()
		if path != realTarget && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			curDepth := strings.Count(filepath.Clean(path), string(os.PathSeparator)) - baseDepth
			if curDepth > maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		// Reject symlinks escaping rootReal
		realFile, err := filepath.EvalSymlinks(path)
		if err != nil || !isWithinRealRoot(realFile, rootReal) {
			return nil
		}
		vs := extract.InspectVolume(realFile)
		if !vs.IsArchive || !vs.IsPrimary {
			return nil
		}
		info, err := os.Stat(realFile)
		if err != nil || info.IsDir() {
			return nil
		}
		relToRoot, _ := filepath.Rel(rootReal, realFile)
		displayPath := filepath.Join(displayRoot, relToRoot)
		relToTarget, _ := filepath.Rel(realTarget, realFile)

		route := extract.RouteLocal7zz
		reason := "NAS 本地挂载压缩包，直调本地 7zzs 单并发解压"
		if !vs.Complete {
			route = extract.RouteSkipMissingVolume
			reason = "分卷不完整，已熔断跳过：" + vs.MissingReason
		}
		volCount := len(vs.Members)
		if volCount <= 0 {
			volCount = 1
		}
		items = append(items, ExtractScanItem{
			ID:            "local_" + displayPath,
			Mode:          "local",
			Name:          name,
			RelPath:       filepath.ToSlash(relToTarget),
			Size:          info.Size(),
			LocalPath:     displayPath,
			VolumeCount:   volCount,
			MissingReason: vs.MissingReason,
			Route:         route,
			RouteReason:   reason,
			CanPeekZip:    strings.EqualFold(filepath.Ext(name), ".zip"),
		})
		return nil
	})

	sort.Slice(items, func(i, j int) bool {
		return strings.ToLower(items[i].RelPath) < strings.ToLower(items[j].RelPath)
	})
	return items, truncated
}

func (s *Server) handleExtractPeek(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode      string `json:"mode"` // cloud_115 | local
		Pickcode  string `json:"pickcode"`
		LocalPath string `json:"local_path"`
		FileName  string `json:"file_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		if strings.TrimSpace(req.LocalPath) != "" {
			mode = "local"
		} else {
			mode = "cloud_115"
		}
	}

	var entries []extract.ZipEntry
	var fileName string

	if mode == "local" {
		realFile, err := s.resolveSafeLocalFile(r.Context(), req.LocalPath)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
			return
		}
		fileName = filepath.Base(realFile)
		zr, err := zip.OpenReader(realFile)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "读取本地 ZIP 目录失败：" + err.Error()})
			return
		}
		defer zr.Close()
		entries = make([]extract.ZipEntry, 0, len(zr.File))
		for _, f := range zr.File {
			entries = append(entries, extract.ZipEntry{
				Name:             f.Name,
				UncompressedSize: f.UncompressedSize64,
				CompressedSize:   f.CompressedSize64,
				IsDir:            f.FileInfo().IsDir(),
				Encrypted:        (f.Flags & 0x1) != 0,
				NonUTF8:          f.NonUTF8,
			})
		}
	} else {
		pickcode := strings.TrimSpace(req.Pickcode)
		if pickcode == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pickcode 不能为空"})
			return
		}
		fileName = strings.TrimSpace(req.FileName)
		if fileName == "" {
			fileName = pickcode + ".zip"
		}
		s.mu.RLock()
		client := s.client
		s.mu.RUnlock()
		if client == nil {
			writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置并保存 115 Cookie"})
			return
		}
		if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		dl, err := client.DownloadURL(r.Context(), pickcode)
		if err != nil || dl.URL == "" {
			msg := "获取 115 直链失败"
			if err != nil {
				msg += "：" + err.Error()
			}
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": msg})
			return
		}
		hdr := make(http.Header, len(dl.Headers))
		for k, v := range dl.Headers {
			hdr.Set(k, v)
		}
		peekCtx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		var peekErr error
		entries, peekErr = extract.PeekRemoteZip(peekCtx, &http.Client{Timeout: 25 * time.Second}, dl.URL, hdr)
		if peekErr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "HTTP Range 远程读取 ZIP 目录失败：" + peekErr.Error()})
			return
		}
	}

	encryptedCount := 0
	nonUTF8Count := 0
	for _, e := range entries {
		if e.Encrypted {
			encryptedCount++
		}
		if e.NonUTF8 {
			nonUTF8Count++
		}
	}
	totalEntries := len(entries)
	truncated := false
	if len(entries) > maxZipPeekEntries {
		entries = entries[:maxZipPeekEntries]
		truncated = true
	}

	unpackCfg := s.loadUnpackConfig(r.Context())
	dec := extract.DecideRoute(extract.RouteInput{
		Filename:           fileName,
		KnownNonUTF8:       nonUTF8Count > 0,
		IsEncrypted:        encryptedCount > 0,
		PasswordCandidates: len(unpackCfg.Passwords),
		HasDirectURL:       mode == "cloud_115",
		ZipAlreadyPeeked:   true,
	})
	if mode == "local" {
		dec = extract.RouteDecision{Route: extract.RouteLocal7zz, Reason: "NAS 本地挂载 ZIP，直调本地 7zzs 解压"}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"mode":              mode,
		"file_name":         fileName,
		"total_entries":     totalEntries,
		"encrypted_count":   encryptedCount,
		"has_encrypted":     encryptedCount > 0,
		"has_non_utf8":      nonUTF8Count > 0,
		"truncated":         truncated,
		"recommended_route": dec.Route,
		"reason":            dec.Reason,
		"entries":           entries,
	})
}

func (s *Server) resolveSafeLocalFile(ctx context.Context, rawPath string) (string, error) {
	if strings.ContainsRune(rawPath, 0) {
		return "", fmt.Errorf("路径包含非法字符")
	}
	cleaned := filepath.Clean(strings.TrimSpace(rawPath))
	if !filepath.IsAbs(cleaned) || cleaned == "/" {
		return "", fmt.Errorf("仅允许访问已挂载根目录内的绝对文件路径")
	}
	roots := s.allowedLocalRoots(ctx)
	lexicalOK := false
	for _, rt := range roots {
		if isWithinRealRoot(cleaned, filepath.Clean(rt.Path)) {
			lexicalOK = true
			break
		}
	}
	if !lexicalOK {
		return "", fmt.Errorf("路径越界：仅允许操作已配置的 NAS 挂载目录内的文件")
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return "", fmt.Errorf("文件不存在或无法访问：%v", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("目标路径不是有效文件")
	}
	for _, rt := range roots {
		if !rt.Exists {
			continue
		}
		rr, err := filepath.EvalSymlinks(rt.Path)
		if err == nil && isWithinRealRoot(resolved, rr) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("路径越界：符号链接指向允许目录之外")
}

func (s *Server) handleExtractLocalPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LocalPath string `json:"local_path"`
		Password  string `json:"password"`
		OutputDir string `json:"output_dir"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	taskID, statusCode, err := s.submitLocalPathExtract(r.Context(), req.LocalPath, req.Password, req.OutputDir, "manual")
	if err != nil {
		writeJSON(w, statusCode, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": taskID})
}

func (s *Server) submitLocalPathExtract(ctx context.Context, rawPath, explicitPwd, customOutDir, trigger string) (int64, int, error) {
	realFile, err := s.resolveSafeLocalFile(ctx, rawPath)
	if err != nil {
		return 0, http.StatusForbidden, err
	}
	vs := extract.InspectVolume(realFile)
	if !vs.IsArchive {
		return 0, http.StatusBadRequest, fmt.Errorf("该文件不是受支持的压缩包格式")
	}
	if !vs.IsPrimary {
		return 0, http.StatusBadRequest, fmt.Errorf("请对分卷首卷（如 .part1.rar / .001）触发解压")
	}
	if !vs.Complete {
		return 0, http.StatusBadRequest, fmt.Errorf("分卷不完整，已熔断跳过：%s", vs.MissingReason)
	}
	bin := detectSevenZipBin()
	if bin == "" {
		return 0, http.StatusServiceUnavailable, fmt.Errorf("容器未检测到 7zz/7z 二进制，无法执行本地解压")
	}

	var validatedOut string
	if strings.TrimSpace(customOutDir) != "" {
		outReal, _, _, outErr := resolveSafeLocalDir(customOutDir, s.allowedLocalRoots(ctx))
		if outErr != nil {
			return 0, http.StatusForbidden, fmt.Errorf("输出目录越界或不可用：%v", outErr)
		}
		validatedOut = outReal
	}

	baseName := filepath.Base(realFile)
	prefix := "NAS 本地解压："
	if trigger == "monitor" {
		prefix = "本地监控自动解压："
	}
	t, err := s.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: realFile,
		Identity:  fmt.Sprintf("localpath_%d", time.Now().UnixNano()),
		Title:     prefix + baseName,
		Status:    "queued",
		Stage:     "local_extract",
		Detail:    "已加入本地 7zz 单并发队列，等待执行...",
	})
	if err != nil {
		return 0, http.StatusInternalServerError, err
	}
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交 " + prefix + baseName})

	go func(taskID int64, srcFile, pwd, outOverride, sevenBin string) {
		defer func() { _ = recover() }()
		s.localExtractMu.Lock()
		defer s.localExtractMu.Unlock()

		bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()

		_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"queued"}, "running", "local_extract", "正在检查空间并调用本地 7zz 解压...")
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "开始本地 7zz 解压：" + filepath.Base(srcFile)})

		baseOut := outOverride
		if baseOut == "" {
			baseOut = s.effectiveLocalExtractBaseDir(bgCtx)
		}
		if err := s.checkStagingFreeSpace(bgCtx, baseOut); err != nil {
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", err.Error())
			s.store.AppendLog(bgCtx, "extract", "error", err.Error())
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: err.Error()})
			return
		}

		unpackCfg := s.loadUnpackConfig(bgCtx)
		pwds := make([]string, 0, len(unpackCfg.Passwords)+1)
		if strings.TrimSpace(pwd) != "" {
			pwds = append(pwds, strings.TrimSpace(pwd))
		}
		pwds = append(pwds, unpackCfg.Passwords...)

		targetParent := baseOut
		if unpackCfg.OutputDateDir == nil || *unpackCfg.OutputDateDir {
			targetParent = filepath.Join(baseOut, time.Now().Format("2006-01-02"))
		}
		folderName := strings.TrimSuffix(filepath.Base(srcFile), filepath.Ext(srcFile))
		destDir := filepath.Join(targetParent, folderName)
		_ = os.MkdirAll(filepath.Dir(destDir), 0o755)

		res, exErr := extract.NewEngine().Extract(bgCtx, extract.Options{
			Binary:           sevenBin,
			Source:           srcFile,
			OutputDir:        destDir,
			Passwords:        pwds,
			MaxDictMB:        256,
			SquashRoot:       unpackCfg.SquashRoot == nil || *unpackCfg.SquashRoot,
			DisableRecursion: true,
		})
		if exErr != nil {
			msg := "NAS 本地 7zz 解压失败：" + exErr.Error()
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", msg)
			s.store.AppendLog(bgCtx, "extract", "error", msg)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
			s.notifyEvent(bgCtx, "failed", "Loom 本地解压失败", filepath.Base(srcFile)+"\n"+exErr.Error())
			return
		}

		// Optional OCR cover hint when loom-ocr is enabled (best-effort, never fails extraction)
		ocrNote := s.tryOCRSampleOnExtracted(bgCtx, res.Files)
		msg := fmt.Sprintf("NAS 本地 7zz 解压完成（共 %d 个文件），输出：%s%s", len(res.Files), res.OutputPath, ocrNote)
		_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "done", "done", msg)
		s.store.AppendLog(bgCtx, "extract", "info", msg)
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
		s.notifyEvent(bgCtx, "done", "Loom 本地解压完成", msg)
	}(t.ID, realFile, explicitPwd, validatedOut, bin)

	return t.ID, http.StatusAccepted, nil
}

func (s *Server) tryOCRSampleOnExtracted(ctx context.Context, files []extract.ExtractedFile) string {
	s.mu.RLock()
	oc := s.ocrClient
	s.mu.RUnlock()
	if oc == nil || !oc.Enabled() {
		return ""
	}
	for _, ef := range files {
		f := ef.Path
		ext := strings.ToLower(filepath.Ext(f))
		if ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" {
			continue
		}
		info, err := os.Stat(f)
		if err != nil || info.Size() <= 0 || info.Size() > 4*1024*1024 {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		ocrCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		res, err := oc.Recognize(ocrCtx, filepath.Base(f), raw)
		cancel()
		if err == nil && strings.TrimSpace(res.Text) != "" {
			snippet := strings.TrimSpace(res.Text)
			if len([]rune(snippet)) > 48 {
				snippet = string([]rune(snippet)[:48]) + "…"
			}
			return fmt.Sprintf("（OCR 封面识别：%s）", snippet)
		}
		break
	}
	return ""
}

// localStabilityEntry tracks size/mtime across low-frequency polls to prevent triggering on in-progress downloads (CloudDrive2 / SMB safe).
type localStabilityEntry struct {
	size       int64
	modTime    int64
	stableHits int
	triggered  bool
}

type localMonitorTracker struct {
	mu      sync.Mutex
	entries map[string]*localStabilityEntry
}

func newLocalMonitorTracker() *localMonitorTracker {
	return &localMonitorTracker{entries: make(map[string]*localStabilityEntry)}
}

// observe returns true only when a file has non-zero size, is older than minAge,
// and kept identical size+modTime across >= 2 consecutive polls without having been triggered before.
func (tr *localMonitorTracker) observe(path string, size int64, modTime time.Time, now time.Time, minAge time.Duration) bool {
	if size <= 0 {
		return false
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.entries) >= localMonitorMaxTracked {
		clear(tr.entries)
	}
	mt := modTime.UnixNano()
	cur, ok := tr.entries[path]
	if !ok {
		tr.entries[path] = &localStabilityEntry{size: size, modTime: mt, stableHits: 1}
		return false
	}
	if cur.size != size || cur.modTime != mt {
		cur.size = size
		cur.modTime = mt
		cur.stableHits = 1
		cur.triggered = false
		return false
	}
	if cur.triggered {
		return false
	}
	cur.stableHits++
	if cur.stableHits >= 2 && now.Sub(modTime) >= minAge {
		cur.triggered = true
		return true
	}
	return false
}

func (s *Server) startLocalMonitor(ctx context.Context) {
	tracker := newLocalMonitorTracker()
	go func() {
		ticker := time.NewTicker(localMonitorPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.pollLocalMonitoredDirs(ctx, tracker)
			}
		}
	}()
}

func (s *Server) pollLocalMonitoredDirs(ctx context.Context, tracker *localMonitorTracker) {
	if detectSevenZipBin() == "" {
		return
	}
	var srcCfg SourcesConfig
	if ok, err := s.store.GetJSON(ctx, "sources_config", &srcCfg); err != nil || !ok || len(srcCfg.Items) == 0 {
		return
	}
	roots := s.allowedLocalRoots(ctx)
	now := time.Now()
	triggeredCount := 0

	for _, src := range srcCfg.Items {
		if !src.Enabled || src.Kind != "local_dir" || strings.TrimSpace(src.Target) == "" {
			continue
		}
		realDir, matchedRoot, rootReal, err := resolveSafeLocalDir(src.Target, roots)
		if err != nil {
			continue
		}
		items, _ := scanLocalArchives(realDir, matchedRoot.Path, rootReal, 3)
		for _, it := range items {
			if it.Route != extract.RouteLocal7zz || it.LocalPath == "" {
				continue
			}
			realFile, err := s.resolveSafeLocalFile(ctx, it.LocalPath)
			if err != nil {
				continue
			}
			info, err := os.Stat(realFile)
			if err != nil || info.IsDir() {
				continue
			}
			if tracker.observe(realFile, info.Size(), info.ModTime(), now, localMonitorMinAge) {
				if _, _, subErr := s.submitLocalPathExtract(ctx, it.LocalPath, "", "", "monitor"); subErr == nil {
					triggeredCount++
					if triggeredCount >= localMonitorMaxPerTick {
						return
					}
				}
			}
		}
	}
}
