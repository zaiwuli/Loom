package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
)

const (
	defaultMinFreeSpaceGB = 5
	maxLocalFolderEntries = 500
)

var (
	errPathForbidden  = errors.New("路径越界：仅允许访问已配置的 NAS 挂载根目录下的路径")
	errPathNotMounted = errors.New("目录不存在或尚未挂载")
)

type LocalPathsConfig struct {
	MediaRoot      string `json:"media_root"`
	WorkDir        string `json:"work_dir"`
	ExtractOutput  string `json:"extract_output"`
	MinFreeSpaceGB int    `json:"min_free_space_gb"`
}

type LocalMountStatus struct {
	Key        string  `json:"key"`
	Label      string  `json:"label"`
	Path       string  `json:"path"`
	Exists     bool    `json:"exists"`
	IsDir      bool    `json:"is_dir"`
	Readable   bool    `json:"readable"`
	Writable   bool    `json:"writable"`
	TotalBytes uint64  `json:"total_bytes"`
	FreeBytes  uint64  `json:"free_bytes"`
	AvailBytes uint64  `json:"avail_bytes"`
	FreeGB     float64 `json:"free_gb"`
	TotalGB    float64 `json:"total_gb"`
	LowSpace   bool    `json:"low_space"`
	Warning    string  `json:"warning,omitempty"`
}

type LocalFolderItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type LocalBreadcrumb struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type LocalRootOption struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
}

func (s *Server) hardMediaRoot() string {
	media := strings.TrimSpace(s.cfg.MediaRoot)
	if media == "" {
		media = "/media"
	}
	return filepath.Clean(media)
}

func (s *Server) hardWorkDir() string {
	work := strings.TrimSpace(s.cfg.WorkDir)
	if work == "" {
		work = "/work"
	}
	return filepath.Clean(work)
}

func (s *Server) defaultLocalPathsConfig() LocalPathsConfig {
	return LocalPathsConfig{
		MediaRoot:      s.hardMediaRoot(),
		WorkDir:        s.hardWorkDir(),
		ExtractOutput:  "",
		MinFreeSpaceGB: defaultMinFreeSpaceGB,
	}
}

func (s *Server) loadLocalPathsConfig(ctx context.Context) LocalPathsConfig {
	cfg := s.defaultLocalPathsConfig()
	if ok, err := s.store.GetJSON(ctx, "local_paths_config", &cfg); err == nil && ok {
		if cleaned, err := s.validateWithinHardRoot("NAS 媒体总目录", cfg.MediaRoot, s.hardMediaRoot(), false); err == nil {
			cfg.MediaRoot = cleaned
		} else {
			cfg.MediaRoot = s.hardMediaRoot()
		}
		if cleaned, err := s.validateWithinHardRoot("本地 7-Zip 暂存盘", cfg.WorkDir, s.hardWorkDir(), false); err == nil {
			cfg.WorkDir = cleaned
		} else {
			cfg.WorkDir = s.hardWorkDir()
		}
		if cleaned, err := s.validateWithinHardRoot("本地解压输出目录", cfg.ExtractOutput, s.hardMediaRoot(), true); err == nil {
			cfg.ExtractOutput = cleaned
		} else {
			cfg.ExtractOutput = ""
		}
	}
	if cfg.MinFreeSpaceGB <= 0 {
		cfg.MinFreeSpaceGB = defaultMinFreeSpaceGB
	}
	if cfg.MinFreeSpaceGB > 1024 {
		cfg.MinFreeSpaceGB = 1024
	}
	return cfg
}

func isForbiddenSystemPath(cleaned, dataDir string) bool {
	if cleaned == "/" {
		return true
	}
	if dataDir != "" {
		cd := filepath.Clean(dataDir)
		if cd != "/" && isWithinRealRoot(cleaned, cd) {
			return true
		}
	}
	for _, sysDir := range []string{"/etc", "/proc", "/sys", "/dev", "/root", "/bin", "/sbin", "/usr", "/lib", "/var"} {
		if isWithinRealRoot(cleaned, sysDir) {
			return true
		}
	}
	return false
}

// verifyAncestorWithinHardRoot resolves symlinks on the deepest existing ancestor of cleaned
// and ensures it stays inside the resolved hardRoot (prevents symlink escape via config).
func verifyAncestorWithinHardRoot(cleaned, hardRoot string) error {
	hardClean := filepath.Clean(hardRoot)
	hardReal, err := filepath.EvalSymlinks(hardClean)
	if err != nil {
		hardReal = hardClean
	}
	cur := cleaned
	for {
		if _, stErr := os.Lstat(cur); stErr == nil {
			resolved, evErr := filepath.EvalSymlinks(cur)
			if evErr != nil {
				return fmt.Errorf("无法解析符号链接：%v", evErr)
			}
			if !isWithinRealRoot(resolved, hardReal) {
				return fmt.Errorf("符号链接越界：真实路径不在挂载根 %s 内", hardClean)
			}
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "/" {
			return nil
		}
		cur = parent
	}
}

func (s *Server) validateWithinHardRoot(label, raw, hardRoot string, allowEmpty bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if allowEmpty {
			return "", nil
		}
		return "", fmt.Errorf("%s不能为空", label)
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("%s包含非法字符", label)
	}
	if !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("%s必须是容器内绝对路径（例如 %s）", label, hardRoot)
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "/" {
		return "", fmt.Errorf("%s不能设置为容器根目录 /", label)
	}
	if isForbiddenSystemPath(cleaned, s.cfg.DataDir) && !isWithinRealRoot(cleaned, filepath.Clean(hardRoot)) {
		return "", fmt.Errorf("%s不能指向容器系统目录或数据目录", label)
	}
	if !isWithinRealRoot(cleaned, filepath.Clean(hardRoot)) {
		return "", fmt.Errorf("%s必须位于容器挂载根 %s 及其子目录内", label, hardRoot)
	}
	if err := verifyAncestorWithinHardRoot(cleaned, hardRoot); err != nil {
		return "", fmt.Errorf("%s%v", label, err)
	}
	return cleaned, nil
}

// validateLocalSourcePath enforces that a monitored local_dir stays inside hardMediaRoot or hardWorkDir.
func (s *Server) validateLocalSourcePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("本地监控目录不能为空")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errors.New("本地监控目录包含非法字符")
	}
	if !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("本地监控目录必须是绝对路径（位于 %s 下）", s.hardMediaRoot())
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "/" {
		return "", errors.New("本地监控目录不能设置为容器根目录 /")
	}
	if isWithinRealRoot(cleaned, s.hardMediaRoot()) {
		if err := verifyAncestorWithinHardRoot(cleaned, s.hardMediaRoot()); err != nil {
			return "", err
		}
		return cleaned, nil
	}
	if isWithinRealRoot(cleaned, s.hardWorkDir()) {
		if err := verifyAncestorWithinHardRoot(cleaned, s.hardWorkDir()); err != nil {
			return "", err
		}
		return cleaned, nil
	}
	return "", fmt.Errorf("本地监控目录越界：必须位于挂载根 %s 或 %s 内", s.hardMediaRoot(), s.hardWorkDir())
}

func (s *Server) saveLocalPathsConfig(ctx context.Context, req LocalPathsConfig) (LocalPathsConfig, error) {
	media, err := s.validateWithinHardRoot("NAS 媒体总目录", req.MediaRoot, s.hardMediaRoot(), false)
	if err != nil {
		return LocalPathsConfig{}, err
	}
	work, err := s.validateWithinHardRoot("本地 7-Zip 暂存盘", req.WorkDir, s.hardWorkDir(), false)
	if err != nil {
		// Allow single-mount NAS setups where work dir lives inside /media (e.g. /media/.loom-work).
		if alt, altErr := s.validateWithinHardRoot("本地 7-Zip 暂存盘", req.WorkDir, s.hardMediaRoot(), false); altErr == nil {
			work = alt
		} else {
			return LocalPathsConfig{}, err
		}
	}
	extractOut, err := s.validateWithinHardRoot("本地解压输出目录", req.ExtractOutput, s.hardMediaRoot(), true)
	if err != nil {
		return LocalPathsConfig{}, err
	}
	minFree := req.MinFreeSpaceGB
	if minFree <= 0 {
		minFree = defaultMinFreeSpaceGB
	}
	if minFree > 1024 {
		minFree = 1024
	}
	clean := LocalPathsConfig{
		MediaRoot:      media,
		WorkDir:        work,
		ExtractOutput:  extractOut,
		MinFreeSpaceGB: minFree,
	}
	if err := s.store.SetJSON(ctx, "local_paths_config", clean); err != nil {
		return LocalPathsConfig{}, err
	}
	return clean, nil
}

// effectiveWorkCacheDir returns the configured /work staging directory when mounted & writable, falling back to DataDir/cache.
func (s *Server) effectiveWorkCacheDir(ctx context.Context) string {
	cfg := s.loadLocalPathsConfig(ctx)
	if cfg.WorkDir != "" {
		st := inspectMountPath("work", "本地 7-Zip 暂存盘", cfg.WorkDir, cfg.MinFreeSpaceGB)
		if st.Exists && st.IsDir && st.Writable {
			return filepath.Join(cfg.WorkDir, "cache")
		}
	}
	mediaRoot := s.hardMediaRoot()
	mediaSt := inspectMountPath("media", "NAS 媒体总目录", mediaRoot, cfg.MinFreeSpaceGB)
	if mediaSt.Exists && mediaSt.IsDir && mediaSt.Writable {
		fallbackWork := filepath.Join(mediaRoot, ".loom-work")
		if err := os.MkdirAll(fallbackWork, 0o755); err == nil {
			return filepath.Join(fallbackWork, "cache")
		}
	}
	base := strings.TrimSpace(s.cfg.DataDir)
	if base == "" {
		base = "/data"
	}
	return filepath.Join(base, "cache")
}

// effectiveLocalExtractBaseDir returns the preferred local extraction output base directory.
func (s *Server) effectiveLocalExtractBaseDir(ctx context.Context) string {
	cfg := s.loadLocalPathsConfig(ctx)
	if cfg.ExtractOutput != "" {
		if _, err := s.validateWithinHardRoot("本地解压输出目录", cfg.ExtractOutput, s.hardMediaRoot(), false); err == nil {
			mediaSt := inspectMountPath("media", "NAS 媒体总目录", s.hardMediaRoot(), cfg.MinFreeSpaceGB)
			if mediaSt.Exists && mediaSt.IsDir && mediaSt.Writable {
				_ = os.MkdirAll(cfg.ExtractOutput, 0o755)
			}
			st := inspectMountPath("extract_output", "本地解压输出目录", cfg.ExtractOutput, cfg.MinFreeSpaceGB)
			if st.Exists && st.IsDir && st.Writable {
				return cfg.ExtractOutput
			}
		}
	}
	if cfg.MediaRoot != "" {
		st := inspectMountPath("media", "NAS 媒体总目录", cfg.MediaRoot, cfg.MinFreeSpaceGB)
		if st.Exists && st.IsDir && st.Writable {
			return filepath.Join(cfg.MediaRoot, "解压输出")
		}
	}
	base := strings.TrimSpace(s.cfg.DataDir)
	if base == "" {
		base = "/data"
	}
	return filepath.Join(base, "extracted")
}

// checkFreeSpaceWithReserve verifies dir is writable and has at least min_free_space_gb + extraBytes free.
func (s *Server) checkFreeSpaceWithReserve(ctx context.Context, dir string, extraBytes uint64, label string) error {
	cfg := s.loadLocalPathsConfig(ctx)
	if label == "" {
		label = "目标目录"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("无法创建%s %s: %w", label, dir, err)
	}
	st := inspectMountPath("space", label, dir, cfg.MinFreeSpaceGB)
	if !st.Writable {
		return fmt.Errorf("%s不可写：%s", label, dir)
	}
	needBytes := uint64(cfg.MinFreeSpaceGB)*1024*1024*1024 + extraBytes
	if st.TotalBytes > 0 && st.AvailBytes < needBytes {
		needGB := round1(float64(needBytes) / (1024 * 1024 * 1024))
		return fmt.Errorf("%s %s 剩余空间不足（当前 %.1f GB，需至少 %.1f GB 含安全阈值），已中止解压防爆盘", label, dir, st.FreeGB, needGB)
	}
	return nil
}

// checkStagingFreeSpace verifies that dir's filesystem has at least min_free_space_gb available.
func (s *Server) checkStagingFreeSpace(ctx context.Context, dir string) error {
	return s.checkFreeSpaceWithReserve(ctx, dir, 0, "暂存盘")
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func inspectMountPath(key, label, target string, minFreeGB int) LocalMountStatus {
	st := LocalMountStatus{
		Key:   key,
		Label: label,
		Path:  target,
	}
	if strings.TrimSpace(target) == "" {
		st.Warning = "未配置路径"
		return st
	}
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			st.Warning = "目录未挂载或不存在"
		} else {
			st.Warning = "无法访问：" + err.Error()
		}
		return st
	}
	st.Exists = true
	st.IsDir = info.IsDir()
	if !st.IsDir {
		st.Warning = "路径不是目录"
		return st
	}

	if f, err := os.Open(target); err == nil {
		_, readErr := f.Readdirnames(1)
		_ = f.Close()
		if readErr == nil || errors.Is(readErr, os.ErrNotExist) || readErr.Error() == "EOF" {
			st.Readable = true
		}
	}

	// Use POSIX W_OK (0x2) instead of creating temp probe files to avoid waking NAS HDDs or writing to FUSE mounts.
	if syscall.Access(target, 0x2) == nil {
		st.Writable = true
	}

	var fsStat syscall.Statfs_t
	if err := syscall.Statfs(target, &fsStat); err == nil && fsStat.Bsize > 0 {
		bsize := uint64(fsStat.Bsize)
		st.TotalBytes = fsStat.Blocks * bsize
		st.FreeBytes = fsStat.Bfree * bsize
		st.AvailBytes = fsStat.Bavail * bsize
		st.TotalGB = round1(float64(st.TotalBytes) / (1024 * 1024 * 1024))
		st.FreeGB = round1(float64(st.AvailBytes) / (1024 * 1024 * 1024))
		if minFreeGB > 0 && st.AvailBytes < uint64(minFreeGB)*1024*1024*1024 {
			st.LowSpace = true
		}
	}

	switch {
	case !st.Readable:
		st.Warning = "无读取权限"
	case !st.Writable:
		st.Warning = "仅可读（无写入权限）"
	case st.LowSpace:
		st.Warning = fmt.Sprintf("剩余空间不足（%.1f GB < %d GB 安全阈值）", st.FreeGB, minFreeGB)
	}
	return st
}

// allowedLocalRoots returns the deduplicated list of permitted local browse roots, always bounded by hard roots.
func (s *Server) allowedLocalRoots(ctx context.Context) []LocalRootOption {
	cfg := s.loadLocalPathsConfig(ctx)
	candidates := []LocalRootOption{
		{Key: "media", Label: "NAS 媒体总目录", Path: cfg.MediaRoot},
		{Key: "work", Label: "7-Zip 暂存盘", Path: cfg.WorkDir},
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]LocalRootOption, 0, len(candidates))
	for _, c := range candidates {
		p := filepath.Clean(strings.TrimSpace(c.Path))
		if p == "" || p == "/" || !filepath.IsAbs(p) || seen[p] {
			continue
		}
		seen[p] = true
		info, err := os.Stat(p)
		c.Path = p
		c.Exists = err == nil && info.IsDir()
		out = append(out, c)
	}
	return out
}

func isWithinRealRoot(targetReal, rootReal string) bool {
	if targetReal == "" || rootReal == "" || rootReal == "/" {
		return false
	}
	if targetReal == rootReal {
		return true
	}
	return strings.HasPrefix(targetReal, rootReal+string(os.PathSeparator))
}

// resolveSafeLocalDir validates rawPath against allowed roots, blocking path traversal and symlink escapes.
func resolveSafeLocalDir(rawPath string, roots []LocalRootOption) (realTarget string, matchedRoot LocalRootOption, rootReal string, err error) {
	if strings.ContainsRune(rawPath, 0) {
		return "", LocalRootOption{}, "", fmt.Errorf("%w: 包含非法空字节", errPathForbidden)
	}
	cleaned := filepath.Clean(strings.TrimSpace(rawPath))
	if !filepath.IsAbs(cleaned) || cleaned == "/" {
		return "", LocalRootOption{}, "", errPathForbidden
	}

	lexicalAllowed := false
	for _, r := range roots {
		if isWithinRealRoot(cleaned, filepath.Clean(r.Path)) {
			lexicalAllowed = true
			break
		}
	}
	if !lexicalAllowed {
		return "", LocalRootOption{}, "", errPathForbidden
	}

	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			return "", LocalRootOption{}, "", fmt.Errorf("%w：%s", errPathNotMounted, cleaned)
		}
		return "", LocalRootOption{}, "", fmt.Errorf("无法解析路径：%v", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", LocalRootOption{}, "", errors.New("目标路径不是有效目录")
	}

	for _, r := range roots {
		if !r.Exists {
			continue
		}
		rr, err := filepath.EvalSymlinks(r.Path)
		if err != nil {
			continue
		}
		if isWithinRealRoot(resolved, rr) {
			return resolved, r, rr, nil
		}
	}
	return "", LocalRootOption{}, "", errPathForbidden
}

func (s *Server) handleLocalStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadLocalPathsConfig(r.Context())
	dataDir := strings.TrimSpace(s.cfg.DataDir)
	if dataDir == "" {
		dataDir = "/data"
	}
	mounts := []LocalMountStatus{
		inspectMountPath("media", "NAS 媒体总目录", cfg.MediaRoot, cfg.MinFreeSpaceGB),
		inspectMountPath("work", "本地 7-Zip 暂存盘", cfg.WorkDir, cfg.MinFreeSpaceGB),
		inspectMountPath("data", "Loom 数据目录", dataDir, 1),
	}
	if cfg.ExtractOutput != "" {
		mounts = append(mounts, inspectMountPath("extract_output", "本地解压输出目录", cfg.ExtractOutput, cfg.MinFreeSpaceGB))
	}
	bin := detectSevenZipBin()
	writeJSON(w, http.StatusOK, map[string]any{
		"mounts":             mounts,
		"local_config":       cfg,
		"allowed_roots":      s.allowedLocalRoots(r.Context()),
		"sevenzip_available": bin != "",
		"sevenzip_bin":       bin,
		"min_free_space_gb":  cfg.MinFreeSpaceGB,
	})
}

func (s *Server) handleLocalFolders(w http.ResponseWriter, r *http.Request) {
	roots := s.allowedLocalRoots(r.Context())
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		for _, rt := range roots {
			if rt.Exists {
				rawPath = rt.Path
				break
			}
		}
		if rawPath == "" && len(roots) > 0 {
			rawPath = roots[0].Path
		}
	}

	realTarget, matchedRoot, rootReal, err := resolveSafeLocalDir(rawPath, roots)
	if err != nil {
		status := http.StatusForbidden
		if errors.Is(err, errPathNotMounted) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{
			"error": err.Error(),
			"roots": roots,
		})
		return
	}

	entries, err := os.ReadDir(realTarget)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error": "读取目录失败：" + err.Error(),
			"roots": roots,
		})
		return
	}

	folders := make([]LocalFolderItem, 0, 32)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		// Fast-skip plain files before hitting EvalSymlinks/Stat (important for FUSE/SMB).
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		childPath := filepath.Join(realTarget, name)
		childReal, err := filepath.EvalSymlinks(childPath)
		if err != nil || !isWithinRealRoot(childReal, rootReal) {
			continue
		}
		info, err := os.Stat(childReal)
		if err != nil || !info.IsDir() {
			continue
		}
		rel, err := filepath.Rel(rootReal, childReal)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		displayPath := filepath.Join(matchedRoot.Path, rel)
		folders = append(folders, LocalFolderItem{
			Name: name,
			Path: displayPath,
		})
	}
	sort.Slice(folders, func(i, j int) bool {
		return strings.ToLower(folders[i].Name) < strings.ToLower(folders[j].Name)
	})
	truncated := false
	if len(folders) > maxLocalFolderEntries {
		folders = folders[:maxLocalFolderEntries]
		truncated = true
	}

	relCur, _ := filepath.Rel(rootReal, realTarget)
	displayCur := matchedRoot.Path
	parentPath := ""
	breadcrumbs := []LocalBreadcrumb{{Name: matchedRoot.Path, Path: matchedRoot.Path}}
	if relCur != "" && relCur != "." {
		parts := strings.Split(relCur, string(os.PathSeparator))
		acc := matchedRoot.Path
		for _, seg := range parts {
			if seg == "" || seg == "." {
				continue
			}
			acc = filepath.Join(acc, seg)
			breadcrumbs = append(breadcrumbs, LocalBreadcrumb{Name: seg, Path: acc})
		}
		displayCur = acc
		if len(breadcrumbs) >= 2 {
			parentPath = breadcrumbs[len(breadcrumbs)-2].Path
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":        displayCur,
		"parent_path": parentPath,
		"root_path":   matchedRoot.Path,
		"breadcrumbs": breadcrumbs,
		"folders":     folders,
		"truncated":   truncated,
		"roots":       roots,
	})
}

type PathsCenterPayload struct {
	P115 struct {
		Connected     bool   `json:"connected"`
		CloudRootCID  string `json:"cloud_root_cid"`
		CloudRootName string `json:"cloud_root_name,omitempty"`
		OfflineCID    string `json:"offline_cid"`
		OfflineName   string `json:"offline_name,omitempty"`
	} `json:"p115"`
	Unpack struct {
		ExtractOutputCID   string `json:"extract_output_cid"`
		ExtractOutputName  string `json:"extract_output_name,omitempty"`
		OriginalArchiveCID string `json:"original_archive_cid,omitempty"`
	} `json:"unpack"`
	Archive struct {
		DefaultOutputRootCID string `json:"default_output_root_cid"`
	} `json:"archive"`
	Local   LocalPathsConfig `json:"local"`
	Sources []SourceItem     `json:"sources"`
}

func (s *Server) buildPathsCenterPayload(ctx context.Context) PathsCenterPayload {
	var out PathsCenterPayload
	s.mu.RLock()
	pc := s.p115
	s.mu.RUnlock()
	out.P115.Connected = pc.HasCookie
	out.P115.CloudRootCID = pc.CloudRootCID
	out.P115.CloudRootName = pc.CloudRootName
	out.P115.OfflineCID = pc.OfflineCID
	out.P115.OfflineName = pc.OfflineName

	unpackCfg := s.loadUnpackConfig(ctx)
	out.Unpack.ExtractOutputCID = unpackCfg.ExtractOutputCID
	out.Unpack.ExtractOutputName = unpackCfg.ExtractOutputName
	out.Unpack.OriginalArchiveCID = unpackCfg.OriginalArchiveCID

	if rulesCfg, err := s.store.LoadRules(ctx); err == nil {
		out.Archive.DefaultOutputRootCID = rulesCfg.DefaultOutputRootCID
	}

	out.Local = s.loadLocalPathsConfig(ctx)

	var srcCfg SourcesConfig
	_, _ = s.store.GetJSON(ctx, "sources_config", &srcCfg)
	if srcCfg.Items == nil {
		srcCfg.Items = []SourceItem{}
	}
	out.Sources = srcCfg.Items
	return out
}

func (s *Server) handleGetPathsCenter(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildPathsCenterPayload(r.Context()))
}

func (s *Server) handlePutPathsCenter(w http.ResponseWriter, r *http.Request) {
	var req PathsCenterPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	// Pre-validate all local paths & local_dir sources against hard sandbox roots BEFORE any writes.
	if _, err := s.validateWithinHardRoot("NAS 媒体总目录", req.Local.MediaRoot, s.hardMediaRoot(), false); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if _, err := s.validateWithinHardRoot("本地 7-Zip 暂存盘", req.Local.WorkDir, s.hardWorkDir(), false); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if _, err := s.validateWithinHardRoot("本地解压输出目录", req.Local.ExtractOutput, s.hardMediaRoot(), true); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	cleanSources := make([]SourceItem, 0, len(req.Sources))
	for i, it := range req.Sources {
		target := strings.TrimSpace(it.Target)
		if target == "" {
			continue
		}
		if strings.TrimSpace(it.ID) == "" {
			it.ID = fmt.Sprintf("src_%d_%d", time.Now().Unix(), i)
		}
		if it.Kind != "local_dir" {
			it.Kind = "cloud_115"
		} else {
			cleanedTarget, vErr := s.validateLocalSourcePath(target)
			if vErr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": vErr.Error()})
				return
			}
			target = cleanedTarget
		}
		if strings.TrimSpace(it.Name) == "" {
			it.Name = target
		}
		it.Target = target
		cleanSources = append(cleanSources, it)
	}

	// 1. Save local mount paths.
	if _, err := s.saveLocalPathsConfig(r.Context(), req.Local); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	// 2. Read latest p115_config from SQLite to preserve both CookieSealed and any legacy plaintext Cookie.
	var curP115 P115Config
	_, _ = s.store.GetJSON(r.Context(), "p115_config", &curP115)
	if curP115.CookieSealed == "" && strings.TrimSpace(curP115.Cookie) != "" {
		if sealed, sealErr := s.store.SealString(strings.TrimSpace(curP115.Cookie)); sealErr == nil {
			curP115.CookieSealed = sealed
			curP115.Cookie = ""
			curP115.HasCookie = true
		}
	}
	curP115.CloudRootCID = strings.TrimSpace(req.P115.CloudRootCID)
	curP115.CloudRootName = strings.TrimSpace(req.P115.CloudRootName)
	curP115.OfflineCID = strings.TrimSpace(req.P115.OfflineCID)
	curP115.OfflineName = strings.TrimSpace(req.P115.OfflineName)
	if err := s.store.SetJSON(r.Context(), "p115_config", curP115); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.reloadP115(r.Context())

	// 3. Update unpack output/archive CIDs while preserving passwords & policy toggles.
	unpackCfg := s.loadUnpackConfig(r.Context())
	unpackCfg.ExtractOutputCID = strings.TrimSpace(req.Unpack.ExtractOutputCID)
	unpackCfg.ExtractOutputName = strings.TrimSpace(req.Unpack.ExtractOutputName)
	if strings.TrimSpace(req.Unpack.OriginalArchiveCID) != "" {
		unpackCfg.OriginalArchiveCID = strings.TrimSpace(req.Unpack.OriginalArchiveCID)
	}
	if err := s.saveUnpackConfig(r.Context(), unpackCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	// 4. Update archive default output root CID while preserving all rules.
	if rulesCfg, err := s.store.LoadRules(r.Context()); err == nil {
		rulesCfg.DefaultOutputRootCID = strings.TrimSpace(req.Archive.DefaultOutputRootCID)
		if err := s.store.SaveRules(r.Context(), rulesCfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}

	// 5. Update monitored sources (both cloud_115 & local_dir).
	if err := s.store.SetJSON(r.Context(), "sources_config", SourcesConfig{Items: cleanSources}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	s.store.AppendLog(r.Context(), "system", "info", fmt.Sprintf("已保存目录与路径中心配置（监控目录 %d 个）", len(cleanSources)))
	s.bus.Publish(events.Event{Type: "paths_updated", Topic: "system", Message: "已保存目录与路径中心配置"})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"paths": s.buildPathsCenterPayload(r.Context()),
	})
}

func (s *Server) handleInitLocalDirs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	mediaRoot := s.hardMediaRoot()
	cfg := s.loadLocalPathsConfig(ctx)
	mediaSt := inspectMountPath("media", "NAS 媒体总目录", mediaRoot, cfg.MinFreeSpaceGB)
	if !mediaSt.Exists || !mediaSt.IsDir || !mediaSt.Writable {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{
			"error": fmt.Sprintf("本地总目录 %s 未挂载或不可写，请先在 Docker Compose 中挂载该目录", mediaRoot),
		})
		return
	}

	inboxDir := filepath.Join(mediaRoot, "待解压")
	extractOutDir := filepath.Join(mediaRoot, "解压输出")
	origArchiveDir := filepath.Join(mediaRoot, "原包留存")
	workDir := filepath.Join(mediaRoot, ".loom-work")

	for _, dir := range []string{inboxDir, extractOutDir, origArchiveDir, workDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": fmt.Sprintf("创建目录 %s 失败：%v", dir, err)})
			return
		}
	}

	cfg.MediaRoot = mediaRoot
	cfg.ExtractOutput = extractOutDir
	// If separate /work is not mounted or writable, use /media/.loom-work automatically.
	hardWorkSt := inspectMountPath("work", "本地 7-Zip 暂存盘", s.hardWorkDir(), cfg.MinFreeSpaceGB)
	if !hardWorkSt.Exists || !hardWorkSt.IsDir || !hardWorkSt.Writable {
		cfg.WorkDir = workDir
	}
	if _, err := s.saveLocalPathsConfig(ctx, cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	var srcCfg SourcesConfig
	_, _ = s.store.GetJSON(ctx, "sources_config", &srcCfg)
	hasInbox := false
	for i := range srcCfg.Items {
		if srcCfg.Items[i].Kind == "local_dir" && filepath.Clean(srcCfg.Items[i].Target) == filepath.Clean(inboxDir) {
			srcCfg.Items[i].Enabled = true
			hasInbox = true
			break
		}
	}
	if !hasInbox {
		srcCfg.Items = append(srcCfg.Items, SourceItem{
			ID:      fmt.Sprintf("local_inbox_%d", time.Now().UnixNano()),
			Kind:    "local_dir",
			Name:    "本地待解压",
			Target:  inboxDir,
			Enabled: true,
		})
	}
	_ = s.store.SetJSON(ctx, "sources_config", srcCfg)

	s.store.AppendLog(ctx, "settings", "info", fmt.Sprintf("已一键初始化本地目录：%s、%s、%s", inboxDir, extractOutDir, origArchiveDir))
	s.bus.Publish(events.Event{Type: "settings_updated", Topic: "settings", Message: "已一键初始化本地目录"})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"dirs": map[string]string{
			"inbox":            inboxDir,
			"extract_output":   extractOutDir,
			"original_archive": origArchiveDir,
			"work_dir":         cfg.WorkDir,
		},
	})
}
