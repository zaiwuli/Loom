package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
	"github.com/zaiwuli/Loom/internal/worker"
)

var (
	rePartRar = regexp.MustCompile(`(?i)^(.*)\.part(\d+)\.rar$`)
	reNumVol  = regexp.MustCompile(`(?i)^(.*)\.(\d{3})$`)
)

// checkCloudSplitVolume inspects sibling filenames in the same 115 folder for split volumes and missing parts.
func checkCloudSplitVolume(name string, siblings []string) (bool, string) {
	isSplit, _, warn := extract.InspectCloudVolumeSiblings(name, siblings)
	return isSplit, warn
}

func (s *Server) cacheDir() string {
	return s.effectiveWorkCacheDir(context.Background())
}

func detectSevenZipBin() string {
	for _, bin := range []string{"7zz", "7zzs", "7z"} {
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
	}
	return ""
}

func (s *Server) handleGetCacheStatus(w http.ResponseWriter, r *http.Request) {
	dir := s.cacheDir()
	var totalBytes int64
	var fileCount int
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			totalBytes += info.Size()
			fileCount++
		}
		return nil
	})
	bin := detectSevenZipBin()
	writeJSON(w, http.StatusOK, map[string]any{
		"sevenzip_available": bin != "",
		"sevenzip_bin":       bin,
		"cache_bytes":        totalBytes,
		"cache_mb":           fmt.Sprintf("%.1f", float64(totalBytes)/(1024*1024)),
		"cache_files":        fileCount,
	})
}

func (s *Server) handleClearCache(w http.ResponseWriter, r *http.Request) {
	if !s.localExtractMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前有本地解压任务正在使用缓存，请等待完成后再清理"})
		return
	}
	defer s.localExtractMu.Unlock()
	dir := s.cacheDir()
	entries, err := os.ReadDir(dir)
	removed := 0
	if err == nil {
		for _, e := range entries {
			if os.RemoveAll(filepath.Join(dir, e.Name())) == nil {
				removed++
			}
		}
	}
	s.store.AppendLog(r.Context(), "extract", "info", fmt.Sprintf("已清理本地解压临时缓存（%d 项）", removed))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

// handleLocalExtract streams an archive from 115 via fixed 32KB buffer and runs single-threaded 7-Zip fallback, purging temp cache on exit.
func (s *Server) handleLocalExtract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pickcode  string `json:"pickcode"`
		FID       string `json:"fid"`
		SourceCID string `json:"source_cid"`
		FileName  string `json:"file_name"`
		Password  string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	req.Pickcode = strings.TrimSpace(req.Pickcode)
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
	bin := detectSevenZipBin()
	if bin == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "容器未检测到 7zz/7z 二进制，无法执行本地解压兜底"})
		return
	}

	name := strings.TrimSpace(req.FileName)
	if name == "" {
		name = req.Pickcode + ".archive"
	}
	select {
	case s.localExtractSem <- struct{}{}:
	default:
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "本地 7-Zip 解压队列已满，请等待当前任务完成后再试"})
		return
	}

	ident := "p115_local:" + req.Pickcode
	if existing, err := s.store.FindActiveTaskByIdentity(r.Context(), ident); err == nil && existing != nil {
		<-s.localExtractSem
		writeJSON(w, http.StatusConflict, map[string]any{"error": fmt.Sprintf("该压缩包已在解压队列或已处理过（任务 #%d）", existing.ID)})
		return
	}

	t, createErr := s.store.CreateTask(r.Context(), storage.Task{
		Kind:      "extract",
		SourceURI: req.Pickcode,
		Identity:  ident,
		Title:     "本地 7z 兜底：" + name,
		Status:    "queued",
		Stage:     "local_extract",
		Detail:    "已加入本地 7z 单并发队列，等待执行...",
	})
	if createErr != nil {
		<-s.localExtractSem
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "创建本地解压任务失败：" + createErr.Error()})
		return
	}
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交本地 7z 流式兜底解压：" + name})

	parentCtx := s.bgCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	bgCtx, cancel := context.WithTimeout(parentCtx, 20*time.Minute)
	s.taskCancels.Store(t.ID, cancel)

	go func(taskID int64, pickcode, fileName, explicitPwd, sevenBin string) {
		defer func() {
			s.taskCancels.Delete(taskID)
			cancel()
			<-s.localExtractSem
			_ = recover()
		}()

		s.localExtractMu.Lock()
		defer s.localExtractMu.Unlock()
		if bgCtx.Err() != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued", "running"}, "failed", "local_extract", "本地解压排队超时或已取消")
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "本地解压排队超时或已取消：" + fileName})
			return
		}
		claimed, _ := s.store.TransitionTaskStatus(bgCtx, taskID, []string{"queued"}, "running", "local_extract", "正在从 115 流式拉取并执行单线程本地解压...")
		if !claimed {
			return
		}

		cacheRoot := s.effectiveWorkCacheDir(bgCtx)
		baseOut := s.effectiveLocalExtractBaseDir(bgCtx)
		if err := s.checkFreeSpaceWithReserve(bgCtx, cacheRoot, 0, "暂存盘"); err != nil {
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", err.Error())
			s.store.AppendLog(bgCtx, "extract", "error", err.Error())
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: err.Error()})
			return
		}
		if err := s.checkFreeSpaceWithReserve(bgCtx, baseOut, 0, "本地解压输出盘"); err != nil {
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", err.Error())
			s.store.AppendLog(bgCtx, "extract", "error", err.Error())
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: err.Error()})
			return
		}

		tmpDir := filepath.Join(cacheRoot, fmt.Sprintf("extract-%d", time.Now().UnixNano()))
		_ = os.MkdirAll(tmpDir, 0o755)
		// Immediately purge downloaded temp archive & staging directory when finished!
		defer os.RemoveAll(tmpDir)

		if err := s.gateway.Acquire(bgCtx, p115.P1ActiveTask); err != nil {
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", "限流中止："+err.Error())
			return
		}
		dl, err := client.DownloadURL(bgCtx, pickcode)
		if err != nil || dl.URL == "" {
			errStr := "获取 115 直链失败"
			if err != nil {
				errStr += "：" + err.Error()
			}
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", errStr)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: errStr})
			return
		}

		dlReq, err := http.NewRequestWithContext(bgCtx, http.MethodGet, dl.URL, nil)
		if err != nil {
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", err.Error())
			return
		}
		for k, v := range dl.Headers {
			dlReq.Header.Set(k, v)
		}
		resp, err := (&http.Client{Timeout: 15 * time.Minute}).Do(dlReq)
		if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if resp != nil {
				resp.Body.Close()
			}
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", "流式下载原包失败")
			return
		}
		if resp.ContentLength > 0 {
			if spErr := s.checkFreeSpaceWithReserve(bgCtx, cacheRoot, uint64(resp.ContentLength), "暂存盘"); spErr != nil {
				resp.Body.Close()
				_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", spErr.Error())
				s.store.AppendLog(bgCtx, "extract", "error", spErr.Error())
				return
			}
		}
		localArchive := filepath.Join(tmpDir, filepath.Base(fileName))
		outFile, err := os.Create(localArchive)
		if err != nil {
			resp.Body.Close()
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", err.Error())
			return
		}
		buf := make([]byte, 32*1024)
		written, copyErr := io.CopyBuffer(outFile, io.LimitReader(resp.Body, extract.DefaultMaxBytes+1), buf)
		outFile.Close()
		resp.Body.Close()
		if copyErr != nil {
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", "写入临时缓存失败："+copyErr.Error())
			return
		}
		if written > extract.DefaultMaxBytes {
			msg := fmt.Sprintf("压缩包体积超过本地解压上限（%d GiB），已中止下载", extract.DefaultMaxBytes/(1024*1024*1024))
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", msg)
			s.store.AppendLog(bgCtx, "extract", "error", msg+"："+fileName)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
			s.notifyEvent(bgCtx, "failed", "Loom 本地 7z 解压失败", fileName+"\n"+msg)
			return
		}

		unpackCfg := s.loadUnpackConfig(bgCtx)
		pwds := make([]string, 0, len(unpackCfg.Passwords)+1)
		if strings.TrimSpace(explicitPwd) != "" {
			pwds = append(pwds, strings.TrimSpace(explicitPwd))
		}
		pwds = append(pwds, unpackCfg.Passwords...)

		today := time.Now().Format("2006-01-02")
		dateDir := ""
		finalBaseOut := baseOut
		if unpackCfg.OutputDateDir == nil || *unpackCfg.OutputDateDir {
			dateDir = today
			finalBaseOut = filepath.Join(baseOut, today)
		}
		destDir := filepath.Join(finalBaseOut, safeArchiveFolderName(fileName))
		_ = os.MkdirAll(filepath.Dir(destDir), 0o755)

		res, exErr := extract.NewEngine().Extract(bgCtx, extract.Options{
			Binary:           sevenBin,
			Source:           localArchive,
			OutputDir:        destDir,
			Passwords:        pwds,
			MaxDictMB:        256,
			SquashRoot:       unpackCfg.SquashRoot == nil || *unpackCfg.SquashRoot,
			DisableRecursion: true,
		})
		if exErr != nil {
			if bgCtx.Err() != nil {
				_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued", "running"}, "failed", "local_extract", "本地 7z 解压超时或已取消")
				s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "本地 7z 解压超时或已取消：" + fileName})
				return
			}
			msg := "本地 7z 解压失败：" + exErr.Error()
			_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "failed", "local_extract", msg)
			s.store.AppendLog(bgCtx, "extract", "error", msg)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
			s.notifyEvent(bgCtx, "failed", "Loom 本地 7z 解压失败", fileName+"\n"+exErr.Error())
			return
		}

		if len(res.Files) > 0 {
			if origFID := strings.TrimSpace(req.FID); origFID != "" && strings.TrimSpace(req.SourceCID) != "" {
				s.handlePostExtractOriginal(bgCtx, worker.TaskItem{
					ID:        taskID,
					Kind:      "extract",
					Title:     "本地 7z 兜底：" + fileName,
					SourceURI: pickcode + "|" + origFID + "|" + strings.TrimSpace(req.SourceCID),
				})
			}
		}
		manifestID := ""
		if len(res.Files) > 0 {
			manifestID = s.emitLocalHandoffManifest(bgCtx, taskID, "manual", fileName, 1, written, string(extract.RouteLocal7zz), dateDir, res, unpackCfg.OriginalAction)
		}
		handoffNote := ""
		if manifestID != "" {
			handoffNote = " · 交接清单：" + manifestID
		}
		aliasOut := s.toAliasLocalRef(bgCtx, res.OutputPath)
		msg := fmt.Sprintf("本地 7z 解压完成（共 %d 个文件，已自动清理临时缓存），输出：%s%s", len(res.Files), aliasOut, handoffNote)
		_, _ = s.store.TransitionTaskStatus(bgCtx, taskID, []string{"running"}, "done", "done", msg)
		s.store.AppendLog(bgCtx, "extract", "info", msg)
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
		s.notifyEvent(bgCtx, "done", "Loom 本地 7z 解压完成", msg)
	}(t.ID, req.Pickcode, name, req.Password, bin)

	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": t.ID})
}
