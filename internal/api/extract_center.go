package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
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
	maxCloudExtractScanDirs  = 40
	maxZipPeekEntries        = 500
	localMonitorPollInterval = 5 * time.Minute
	localMonitorMinAge       = 45 * time.Second
	localMonitorMaxTracked   = 5000
	localMonitorMaxPersisted = 2000
	localMonitorMaxPerTick   = 2
	localMonitorStoreKey     = "local_monitor_processed"
)

type ExtractScanItem struct {
	ID            string            `json:"id"`
	Mode          string            `json:"mode"` // cloud_115 | local
	Name          string            `json:"name"`
	RelPath       string            `json:"rel_path"`
	Size          int64             `json:"size"`
	FID           string            `json:"fid,omitempty"`
	Pickcode      string            `json:"pickcode,omitempty"`
	CID           string            `json:"cid,omitempty"`
	LocalPath     string            `json:"local_path,omitempty"`
	VolumeCount   int               `json:"volume_count"`
	MissingReason string            `json:"missing_reason,omitempty"`
	Route         extract.RouteKind `json:"route"`
	RouteReason   string            `json:"route_reason"`
	CanPeekZip    bool              `json:"can_peek_zip"`
}

// safeArchiveFolderName strips compound archive suffixes (.part1.rar, .7z.001, .tar.gz, etc.)
// and guarantees a safe, non-empty single path segment.
func safeArchiveFolderName(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	if base == "" || base == "." || base == ".." {
		return "extracted"
	}
	if m := rePartRar.FindStringSubmatch(base); len(m) == 3 {
		base = m[1]
	} else if m := reNumVol.FindStringSubmatch(base); len(m) == 3 {
		base = m[1]
	}
	lower := strings.ToLower(base)
	for _, compound := range []string{".tar.gz", ".tar.xz", ".tar.bz2", ".tar.zst"} {
		if strings.HasSuffix(lower, compound) {
			base = base[:len(base)-len(compound)]
			break
		}
	}
	if ext := filepath.Ext(base); ext != "" {
		if ext == base {
			return "extracted"
		}
		base = strings.TrimSuffix(base, ext)
	}
	base = strings.TrimSpace(strings.Trim(base, "."))
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, `/\`) {
		return "extracted"
	}
	return base
}

func (s *Server) handleExtractScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode     string `json:"mode"` // cloud_115 | local
		Target   string `json:"target"`
		MaxDepth int    `json:"max_depth"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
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
	dirsScanned := 0

	for len(queue) > 0 && len(items) < maxExtractScanItems {
		if dirsScanned >= maxCloudExtractScanDirs {
			truncated = true
			break
		}
		cur := queue[0]
		queue = queue[1:]
		dirsScanned++

		var dirFiles []p115.CloudFile
		offset := 0
		for pageNum := 0; pageNum < 10; pageNum++ {
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": humanizeError(err)})
				return
			}
			page, err := client.Files(r.Context(), cur.cid, offset)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeError(err)})
				return
			}
			dirFiles = append(dirFiles, page.Files...)
			if page.NextOffset == nil || *page.NextOffset <= offset {
				break
			}
			offset = *page.NextOffset
		}

		siblings := make([]string, 0, len(dirFiles))
		subdirs := make([]p115.CloudFile, 0, 8)
		for _, f := range dirFiles {
			if !f.IsDir {
				siblings = append(siblings, f.Name)
			} else if cur.depth < maxDepth && f.FID != "" && !visited[f.FID] {
				subdirs = append(subdirs, f)
			}
		}
		sortCloudSubdirsNewestDateFirst(subdirs)
		for _, f := range subdirs {
			if !visited[f.FID] {
				visited[f.FID] = true
				nextRel := f.Name
				if cur.rel != "" {
					nextRel = cur.rel + "/" + f.Name
				}
				queue = append(queue, walkNode{cid: f.FID, rel: nextRel, depth: cur.depth + 1})
			}
		}

		for _, f := range dirFiles {
			if f.IsDir {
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
				FID:           f.FID,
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
	_, cnt, _ := extract.InspectCloudVolumeSiblings(primaryName, siblings)
	return cnt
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
		if errors.Is(err, errPathNotMounted) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": humanizeError(err)})
		return
	}

	items, truncated := scanLocalArchives(r.Context(), realTarget, matchedRoot.Path, rootReal, maxDepth)
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":      "local",
		"target":    rawTarget,
		"items":     items,
		"truncated": truncated,
	})
}

func scanLocalArchives(ctx context.Context, realTarget, displayRoot, rootReal string, maxDepth int) ([]ExtractScanItem, bool) {
	items := make([]ExtractScanItem, 0, 32)
	truncated := false
	baseDepth := strings.Count(filepath.Clean(realTarget), string(os.PathSeparator))
	visitedEntries := 0
	const maxWalkEntries = 20000

	_ = filepath.WalkDir(realTarget, func(path string, d fs.DirEntry, walkErr error) error {
		if ctx != nil && ctx.Err() != nil {
			return filepath.SkipAll
		}
		if walkErr != nil {
			return nil
		}
		visitedEntries++
		if visitedEntries > maxWalkEntries || len(items) >= maxExtractScanItems {
			truncated = true
			return filepath.SkipAll
		}
		name := d.Name()
		if path != realTarget && (strings.HasPrefix(name, ".") || (d.IsDir() && name == "原包留存")) {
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
		// Fast-skip non-archive files BEFORE EvalSymlinks to eliminate FUSE/SMB getattr storms.
		if !extract.IsArchiveExt(name) {
			return nil
		}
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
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
	totalEntries := 0
	encryptedCount := 0
	nonUTF8Count := 0
	truncated := false

	if mode == "local" {
		realFile, err := s.resolveSafeLocalFile(r.Context(), req.LocalPath)
		if err != nil {
			status := http.StatusForbidden
			if errors.Is(err, errPathNotMounted) {
				status = http.StatusNotFound
			}
			writeJSON(w, status, map[string]any{"error": humanizeError(err)})
			return
		}
		fileName = filepath.Base(realFile)
		zr, err := zip.OpenReader(realFile)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": humanizeErrorText("读取本地 ZIP 目录失败：" + err.Error())})
			return
		}
		defer zr.Close()
		capSize := len(zr.File)
		if capSize > maxZipPeekEntries {
			capSize = maxZipPeekEntries
		}
		entries = make([]extract.ZipEntry, 0, capSize)
		totalEntries = len(zr.File)
		for _, f := range zr.File {
			enc := (f.Flags & 0x1) != 0
			if enc {
				encryptedCount++
			}
			if f.NonUTF8 {
				nonUTF8Count++
			}
			if len(entries) < maxZipPeekEntries {
				entries = append(entries, extract.ZipEntry{
					Name:             f.Name,
					UncompressedSize: f.UncompressedSize64,
					CompressedSize:   f.CompressedSize64,
					IsDir:            f.FileInfo().IsDir(),
					Encrypted:        enc,
					NonUTF8:          f.NonUTF8,
				})
			} else {
				truncated = true
			}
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
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": humanizeError(err)})
			return
		}
		dl, err := client.DownloadURL(r.Context(), pickcode)
		if err != nil || dl.URL == "" {
			msg := "获取 115 直链失败"
			if err != nil {
				msg += "：" + err.Error()
			}
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeErrorText(msg)})
			return
		}
		hdr := make(http.Header, len(dl.Headers))
		for k, v := range dl.Headers {
			hdr.Set(k, v)
		}
		peekCtx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		rawEntries, peekErr := extract.PeekRemoteZip(peekCtx, s.httpClient, dl.URL, hdr)
		if peekErr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeErrorText("HTTP Range 远程读取 ZIP 目录失败：" + peekErr.Error())})
			return
		}
		totalEntries = len(rawEntries)
		for _, e := range rawEntries {
			if e.Encrypted {
				encryptedCount++
			}
			if e.NonUTF8 {
				nonUTF8Count++
			}
		}
		if len(rawEntries) > maxZipPeekEntries {
			entries = rawEntries[:maxZipPeekEntries]
			truncated = true
		} else {
			entries = rawEntries
		}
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
		return "", fmt.Errorf("%w: 包含非法字符", errPathForbidden)
	}
	cleaned := filepath.Clean(strings.TrimSpace(rawPath))
	if !filepath.IsAbs(cleaned) || cleaned == "/" {
		return "", errPathForbidden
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
		return "", errPathForbidden
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("%w：%s", errPathNotMounted, cleaned)
		}
		return "", fmt.Errorf("文件无法访问：%v", err)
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
	return "", errPathForbidden
}

func (s *Server) handleExtractLocalPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LocalPath string `json:"local_path"`
		Password  string `json:"password"`
		OutputDir string `json:"output_dir"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
		return
	}
	taskID, statusCode, err := s.submitLocalPathExtract(r.Context(), req.LocalPath, req.Password, req.OutputDir, "manual", "", nil)
	if err != nil {
		writeJSON(w, statusCode, map[string]any{"error": humanizeError(err)})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": taskID})
}

func (s *Server) submitLocalPathExtract(ctx context.Context, rawPath, explicitPwd, customOutDir, trigger, monitorFingerprint string, onDone func(success bool)) (int64, int, error) {
	realFile, err := s.resolveSafeLocalFile(ctx, rawPath)
	if err != nil {
		if errors.Is(err, errPathNotMounted) {
			return 0, http.StatusNotFound, err
		}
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

	if strings.TrimSpace(customOutDir) != "" {
		if _, _, _, outErr := resolveSafeLocalDir(customOutDir, s.allowedLocalRoots(ctx)); outErr != nil {
			return 0, http.StatusForbidden, fmt.Errorf("输出目录越界或不可用：%v", outErr)
		}
	}

	select {
	case s.localExtractSem <- struct{}{}:
	default:
		return 0, http.StatusTooManyRequests, fmt.Errorf("本地 7-Zip 解压队列已满，请等待当前任务完成后再试")
	}

	var initArchiveBytes int64
	for _, m := range vs.Members {
		if st, err := os.Stat(m); err == nil && st.Size() > 0 {
			initArchiveBytes += st.Size()
		}
	}
	ident := fmt.Sprintf("local:%s:%d", realFile, initArchiveBytes)
	if existing, err := s.store.FindActiveTaskByIdentity(ctx, ident); err == nil && existing != nil {
		<-s.localExtractSem
		return existing.ID, http.StatusConflict, fmt.Errorf("该压缩包已在解压队列或已处理过（任务 #%d）", existing.ID)
	}

	baseName := filepath.Base(realFile)
	prefix := "NAS 本地解压："
	if trigger == "monitor" {
		prefix = "本地监控自动解压："
	}
	t, err := s.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: realFile,
		Identity:  ident,
		Title:     prefix + baseName,
		Status:    "queued",
		Stage:     "local_extract",
		Detail:    "已加入本地 7zz 单并发队列，等待执行...",
	})
	if err != nil {
		<-s.localExtractSem
		return 0, http.StatusInternalServerError, err
	}
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交 " + prefix + baseName})

	parentCtx := s.getBgCtx()
	queueCtx, queueCancel := context.WithCancel(parentCtx)
	s.taskCancels.Store(t.ID, queueCancel)

	s.safeGo(fmt.Sprintf("local_path_extract_%d", t.ID), func() {
		taskID, origRawPath, pwd, rawOutOverride, sevenBin, fp, doneCb := t.ID, rawPath, explicitPwd, strings.TrimSpace(customOutDir), bin, monitorFingerprint, onDone
		succeeded := false
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("loom local_path_extract panic (task #%d): %v\n%s", taskID, rec, string(debug.Stack()))
				_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued", "running"}, "failed", "local_extract", fmt.Sprintf("本地解压异常：%v", rec))
				s.store.AppendLog(context.Background(), "extract", "error", fmt.Sprintf("NAS 本地解压异常恢复（#%d）：%v", taskID, rec))
				s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "本地解压异常：" + filepath.Base(origRawPath)})
			}
			s.taskCancels.Delete(taskID)
			queueCancel()
			<-s.localExtractSem
			if doneCb != nil {
				doneCb(succeeded)
			}
		}()

		s.localExtractMu.Lock()
		defer s.localExtractMu.Unlock()
		if queueCtx.Err() != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued", "running"}, "failed", "local_extract", "本地解压已取消")
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "本地解压已取消：" + filepath.Base(origRawPath)})
			return
		}
		bgCtx, runCancel := context.WithTimeout(queueCtx, 30*time.Minute)
		defer runCancel()

		claimed, _ := s.store.TransitionTaskStatus(bgCtx, taskID, []string{"queued"}, "running", "local_extract", "正在复验路径与空间并调用本地 7zz 解压...")
		if !claimed {
			return
		}
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "开始本地 7zz 解压：" + filepath.Base(origRawPath)})

		// Re-verify path & symlink boundary after acquiring lock (closes TOCTOU window).
		srcFile, verifyErr := s.resolveSafeLocalFile(bgCtx, origRawPath)
		if verifyErr != nil {
			msg := humanizeErrorText("路径安全复验失败：" + verifyErr.Error())
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", msg)
			s.store.AppendLog(bgCtx, "extract", "error", msg)
			return
		}

		// Compute archive total size across all volume members for disk-space reserve.
		var archiveBytes uint64
		curVS := extract.InspectVolume(srcFile)
		for _, m := range curVS.Members {
			if st, err := os.Stat(m); err == nil && st.Size() > 0 {
				archiveBytes += uint64(st.Size())
			}
		}

		baseOut := ""
		if rawOutOverride != "" {
			outReal, _, _, outErr := resolveSafeLocalDir(rawOutOverride, s.allowedLocalRoots(bgCtx))
			if outErr != nil {
				msg := humanizeErrorText("输出目录安全复验失败：" + outErr.Error())
				_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", msg)
				s.store.AppendLog(bgCtx, "extract", "error", msg)
				return
			}
			baseOut = outReal
		}
		if baseOut == "" {
			baseOut = s.effectiveLocalExtractBaseDir(bgCtx)
		}
		if err := s.checkFreeSpaceWithReserve(bgCtx, baseOut, archiveBytes, "本地解压输出盘"); err != nil {
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", humanizeError(err))
			s.store.AppendLog(bgCtx, "extract", "error", err.Error())
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: humanizeError(err)})
			return
		}

		unpackCfg := s.loadUnpackConfig(bgCtx)
		pwds := make([]string, 0, len(unpackCfg.Passwords)+1)
		if strings.TrimSpace(pwd) != "" {
			pwds = append(pwds, strings.TrimSpace(pwd))
		}
		pwds = append(pwds, unpackCfg.Passwords...)

		targetParent := baseOut
		dateDir := ""
		if unpackCfg.OutputDateDir == nil || *unpackCfg.OutputDateDir {
			dateDir = time.Now().Format("2006-01-02")
			targetParent = filepath.Join(baseOut, dateDir)
		}
		destDir := filepath.Join(targetParent, safeArchiveFolderName(srcFile))
		_ = os.MkdirAll(filepath.Dir(destDir), 0o755)

		res, exErr := s.localExtractEngine.Extract(bgCtx, extract.Options{
			Binary:           sevenBin,
			Source:           srcFile,
			OutputDir:        destDir,
			Passwords:        pwds,
			MaxDictMB:        256,
			SquashRoot:       unpackCfg.SquashRoot == nil || *unpackCfg.SquashRoot,
			DisableRecursion: true,
		})
		if exErr != nil {
			if bgCtx.Err() != nil {
				_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued", "running"}, "failed", "local_extract", "NAS 本地 7zz 解压超时或已取消")
				s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "NAS 本地 7zz 解压超时或已取消：" + filepath.Base(srcFile)})
				return
			}
			msg := humanizeErrorText("NAS 本地 7zz 解压失败：" + exErr.Error())
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", msg)
			s.store.AppendLog(bgCtx, "extract", "error", msg)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
			s.notifyEventFields(bgCtx, "failed", notifyMessage{Icon: "❌", Title: "本地解压失败", Fields: []notifyField{
				{Label: "文件", Value: filepath.Base(srcFile), Code: true},
				{Label: "失败原因", Value: humanizeError(exErr)},
			}})
			return
		}

		succeeded = true
		if fp == "" {
			var maxM time.Time
			for _, m := range curVS.Members {
				if st, err := os.Stat(m); err == nil && st.ModTime().After(maxM) {
					maxM = st.ModTime()
				}
			}
			fp = fmt.Sprintf("%s|%d|%d|%d", srcFile, len(curVS.Members), archiveBytes, maxM.Unix())
		}
		s.markLocalMonitorProcessed(bgCtx, fp)

		// Reuse unpack OriginalAction (keep | archive | delete) only when files were actually extracted.
		origNote := ""
		if len(res.Files) > 0 {
			origNote = s.applyLocalOriginalAction(bgCtx, unpackCfg, curVS.Members)
		}

		triggerName := trigger
		if triggerName == "monitor" {
			triggerName = "local_monitor"
		}
		manifestID := ""
		if len(res.Files) > 0 {
			manifestID = s.emitLocalHandoffManifest(bgCtx, taskID, triggerName, filepath.Base(srcFile), len(curVS.Members), int64(archiveBytes), string(extract.RouteLocal7zz), dateDir, res, unpackCfg.OriginalAction)
		}
		handoffNote := ""
		if manifestID != "" {
			handoffNote = " · 交接清单：" + manifestID
		}
		aliasOut := s.toAliasLocalRef(bgCtx, res.OutputPath)
		msg := fmt.Sprintf("NAS 本地 7zz 解压完成（共 %d 个文件），输出：%s%s%s", len(res.Files), aliasOut, origNote, handoffNote)
		_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "done", "done", msg)
		s.store.AppendLog(bgCtx, "extract", "info", msg)
		if len(res.Files) > 0 && !strings.HasPrefix(aliasOut, "unsupported:/") {
			s.notifySorterLocalDone(bgCtx, taskID, filepath.Base(srcFile), manifestID, aliasOut)
		}
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
		s.notifyEventFields(bgCtx, "done", notifyMessage{Icon: "📦", Title: "本地解压完成", Fields: []notifyField{
			{Label: "文件", Value: filepath.Base(srcFile), Code: true},
			{Label: "输出", Value: aliasOut, Code: true},
			{Label: "文件数", Value: fmt.Sprintf("%d", len(res.Files))},
		}})
	})

	return t.ID, http.StatusAccepted, nil
}

// Persistent processed-fingerprint helpers prevent re-extracting old archives after container restart.
func (s *Server) loadLocalMonitorProcessed(ctx context.Context) map[string]int64 {
	out := make(map[string]int64)
	_, _ = s.store.GetJSON(ctx, localMonitorStoreKey, &out)
	return out
}

func (s *Server) markLocalMonitorProcessed(ctx context.Context, fp string) {
	if fp == "" {
		return
	}
	s.monitorStoreMu.Lock()
	defer s.monitorStoreMu.Unlock()
	m := s.loadLocalMonitorProcessed(ctx)
	m[fp] = time.Now().Unix()
	// Prune oldest entries if over cap instead of wiping everything.
	if len(m) > localMonitorMaxPersisted {
		type kv struct {
			k string
			v int64
		}
		list := make([]kv, 0, len(m))
		for k, v := range m {
			list = append(list, kv{k: k, v: v})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].v < list[j].v })
		drop := len(list) - localMonitorMaxPersisted
		for i := 0; i < drop; i++ {
			delete(m, list[i].k)
		}
	}
	_ = s.store.SetJSON(ctx, localMonitorStoreKey, m)
}

// hasInProgressTempSibling checks ONLY for in-progress temp files sharing the same base stem as this archive/volume set,
// so unrelated qBittorrent/Aria2 downloads in the same folder never paralyze local monitoring.
func hasInProgressTempSibling(realFile string, members []string) bool {
	dir := filepath.Dir(realFile)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	stem := strings.ToLower(safeArchiveFolderName(realFile))
	memberNames := make(map[string]bool, len(members)+1)
	memberNames[strings.ToLower(filepath.Base(realFile))] = true
	for _, m := range members {
		memberNames[strings.ToLower(filepath.Base(m))] = true
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		for _, suffix := range []string{".part", ".tmp", ".crdownload", ".!qb", ".aria2", ".downloading"} {
			if !strings.HasSuffix(lower, suffix) {
				continue
			}
			trimmed := strings.TrimSuffix(lower, suffix)
			if memberNames[trimmed] || (stem != "" && stem != "extracted" && strings.HasPrefix(trimmed, stem)) {
				return true
			}
		}
	}
	return false
}

// localStabilityEntry tracks aggregate (volCount, totalSize, maxModTime) across low-frequency polls.
type localStabilityEntry struct {
	volCount   int
	size       int64
	modTime    int64
	stableHits int
	inFlight   bool
	lastSeen   int64
}

type localMonitorTracker struct {
	mu      sync.Mutex
	entries map[string]*localStabilityEntry
}

func newLocalMonitorTracker() *localMonitorTracker {
	return &localMonitorTracker{entries: make(map[string]*localStabilityEntry)}
}

// observe returns true only when an archive (or full split-volume set) has non-zero size,
// is older than minAge, and kept identical (volCount, totalSize, maxModTime) across >= 2 consecutive polls.
func (tr *localMonitorTracker) observe(path string, volCount int, size int64, modTime time.Time, now time.Time, minAge time.Duration) bool {
	if size <= 0 || volCount <= 0 {
		return false
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.entries) >= localMonitorMaxTracked {
		// Evict only oldest non-inFlight entries instead of clearing all state.
		for k, v := range tr.entries {
			if !v.inFlight && now.Unix()-v.lastSeen > 3600 {
				delete(tr.entries, k)
			}
		}
	}
	mt := modTime.UnixNano()
	cur, ok := tr.entries[path]
	if !ok {
		tr.entries[path] = &localStabilityEntry{volCount: volCount, size: size, modTime: mt, stableHits: 1, lastSeen: now.Unix()}
		return false
	}
	cur.lastSeen = now.Unix()
	if cur.volCount != volCount || cur.size != size || cur.modTime != mt {
		cur.volCount = volCount
		cur.size = size
		cur.modTime = mt
		cur.stableHits = 1
		cur.inFlight = false
		return false
	}
	if cur.inFlight {
		return false
	}
	cur.stableHits++
	if cur.stableHits >= 2 && now.Sub(modTime) >= minAge {
		cur.inFlight = true
		return true
	}
	return false
}

func (tr *localMonitorTracker) resetInFlight(path string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if cur, ok := tr.entries[path]; ok {
		cur.inFlight = false
		cur.stableHits = 0
	}
}

func (s *Server) startLocalMonitor(ctx context.Context) {
	tracker := newLocalMonitorTracker()
	s.safeGo("local_monitor", func() {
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
	})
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
	processed := s.loadLocalMonitorProcessed(ctx)
	now := time.Now()
	triggeredCount := 0

	for _, src := range srcCfg.Items {
		if !src.Enabled || src.Kind != "local_dir" || strings.TrimSpace(src.Target) == "" {
			continue
		}
		realDir, matchedRoot, rootReal, err := resolveSafeLocalDir(src.Target, roots)
		if err != nil || isFUSEPath(realDir) {
			continue
		}
		items, _ := scanLocalArchives(ctx, realDir, matchedRoot.Path, rootReal, 3)
		for _, it := range items {
			if it.Route != extract.RouteLocal7zz || it.LocalPath == "" {
				continue
			}
			realFile, err := s.resolveSafeLocalFile(ctx, it.LocalPath)
			if err != nil {
				continue
			}
			if info, stErr := os.Stat(realFile); stErr == nil && !info.IsDir() {
				quickFP := fmt.Sprintf("%s|1|%d|%d", realFile, info.Size(), info.ModTime().Unix())
				if _, alreadyDone := processed[quickFP]; alreadyDone {
					continue
				}
			}
			vs := extract.InspectVolume(realFile)
			if !vs.IsArchive || !vs.IsPrimary || !vs.Complete || len(vs.Members) == 0 {
				continue
			}
			if hasInProgressTempSibling(realFile, vs.Members) {
				continue
			}
			var totalSize int64
			var maxMod time.Time
			memberOK := true
			for _, m := range vs.Members {
				info, stErr := os.Stat(m)
				if stErr != nil || info.IsDir() || info.Size() <= 0 {
					memberOK = false
					break
				}
				totalSize += info.Size()
				if info.ModTime().After(maxMod) {
					maxMod = info.ModTime()
				}
			}
			if !memberOK {
				continue
			}

			fp := fmt.Sprintf("%s|%d|%d|%d", realFile, len(vs.Members), totalSize, maxMod.Unix())
			if _, alreadyDone := processed[fp]; alreadyDone {
				continue
			}

			if tracker.observe(realFile, len(vs.Members), totalSize, maxMod, now, localMonitorMinAge) {
				fileCopy := realFile
				_, _, subErr := s.submitLocalPathExtract(ctx, it.LocalPath, "", "", "monitor", fp, func(success bool) {
					if !success {
						tracker.resetInFlight(fileCopy)
					}
				})
				if subErr == nil {
					triggeredCount++
					if triggeredCount >= localMonitorMaxPerTick {
						return
					}
				} else {
					tracker.resetInFlight(fileCopy)
				}
			}
		}
	}
}

func (s *Server) applyLocalOriginalAction(ctx context.Context, unpackCfg UnpackConfig, members []string) string {
	action := strings.TrimSpace(unpackCfg.OriginalAction)
	if action == "" || action == "keep" || len(members) == 0 {
		return ""
	}
	roots := s.allowedLocalRoots(ctx)
	safeMembers := make([]string, 0, len(members))
	for _, m := range members {
		realM, err := filepath.EvalSymlinks(m)
		if err != nil {
			continue
		}
		allowed := false
		for _, r := range roots {
			rReal, rErr := filepath.EvalSymlinks(r.Path)
			if rErr != nil {
				rReal = filepath.Clean(r.Path)
			}
			if isWithinRealRoot(realM, rReal) {
				allowed = true
				break
			}
		}
		if allowed {
			safeMembers = append(safeMembers, realM)
		}
	}
	if len(safeMembers) == 0 {
		return ""
	}

	switch action {
	case "delete":
		deleted := 0
		for _, m := range safeMembers {
			if err := os.Remove(m); err == nil {
				deleted++
			}
		}
		if deleted > 0 {
			return fmt.Sprintf("；已删除本地原包（%d 个文件）", deleted)
		}
	case "archive":
		archiveDir := filepath.Join(s.hardMediaRoot(), "原包留存", time.Now().Format("2006-01-02"))
		if err := os.MkdirAll(archiveDir, 0o755); err != nil {
			s.store.AppendLog(ctx, "extract", "warn", "创建本地原包留存目录失败："+err.Error())
			return ""
		}
		moved := 0
		for _, m := range safeMembers {
			dst := uniqueLocalPath(filepath.Join(archiveDir, filepath.Base(m)))
			if err := moveLocalFile(m, dst); err == nil {
				moved++
			}
		}
		if moved > 0 {
			return fmt.Sprintf("；原包已移入原包留存（%d 个文件）", moved)
		}
	}
	return ""
}

func uniqueLocalPath(dst string) string {
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		return dst
	}
	ext := filepath.Ext(dst)
	stem := strings.TrimSuffix(dst, ext)
	for i := 1; i <= 999; i++ {
		cand := fmt.Sprintf("%s_%d%s", stem, i, ext)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext)
}

func moveLocalFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		_ = in.Close()
		return err
	}
	_, cpErr := io.CopyBuffer(out, in, make([]byte, 1024*1024))
	closeInErr := in.Close()
	closeOutErr := out.Close()
	if cpErr != nil || closeInErr != nil || closeOutErr != nil {
		_ = os.Remove(dst)
		if cpErr != nil {
			return cpErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		return closeInErr
	}
	return os.Remove(src)
}
