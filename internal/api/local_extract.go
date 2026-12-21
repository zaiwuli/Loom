package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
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

// downloadBufPool reuses 1MiB download copy buffers across concurrent local
// extracts (semaphore-bounded) instead of allocating per download.
var downloadBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 1024*1024)
		return &b
	},
}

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

type localExtract115Params struct {
	Pickcode         string
	FID              string
	SourceCID        string
	FileName         string
	ExplicitPassword string
	Trigger          string
	Reason           string
}

func (s *Server) enqueueLocalExtractFrom115(ctx context.Context, p localExtract115Params) (storage.Task, int, error) {
	if s.localExtract115Enqueuer != nil {
		return s.localExtract115Enqueuer(ctx, p)
	}
	pickcode := strings.TrimSpace(p.Pickcode)
	if pickcode == "" {
		return storage.Task{}, http.StatusBadRequest, fmt.Errorf("pickcode 不能为空")
	}
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return storage.Task{}, http.StatusPreconditionFailed, fmt.Errorf("请先配置 115 Cookie")
	}
	bin := detectSevenZipBin()
	if bin == "" {
		return storage.Task{}, http.StatusServiceUnavailable, fmt.Errorf("容器未检测到 7zz/7z 二进制，无法执行本地解压兜底")
	}

	name := strings.TrimSpace(p.FileName)
	if name == "" {
		name = pickcode + ".archive"
	}
	select {
	case s.localExtractSem <- struct{}{}:
	default:
		return storage.Task{}, http.StatusTooManyRequests, fmt.Errorf("本地 7-Zip 解压队列已满，请等待当前任务完成后再试")
	}

	ident := "p115_local:" + pickcode
	if existing, err := s.store.FindActiveTaskByIdentity(ctx, ident); err == nil && existing != nil {
		<-s.localExtractSem
		return *existing, http.StatusConflict, fmt.Errorf("该压缩包已在解压队列或已处理过（任务 #%d）", existing.ID)
	}

	trigger := strings.TrimSpace(p.Trigger)
	if trigger == "" {
		trigger = "manual"
	}
	detail := "已加入本地 7z 单并发队列，等待执行..."
	if r := strings.TrimSpace(p.Reason); r != "" {
		detail = r + "，已加入本地 7z 下载解压队列，等待执行..."
	}
	sourceURI := buildCloudExtractSourceMeta(pickcode, p.FID, p.SourceCID, "", trigger)
	t, createErr := s.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: sourceURI,
		Identity:  ident,
		Title:     "本地 7z 兜底：" + name,
		Status:    "queued",
		Stage:     "local_extract",
		Detail:    detail,
	})
	if createErr != nil {
		<-s.localExtractSem
		return storage.Task{}, http.StatusInternalServerError, fmt.Errorf("创建本地解压任务失败：%w", createErr)
	}
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交本地 7z 流式兜底解压：" + name})

	parentCtx := s.getBgCtx()
	queueCtx, queueCancel := context.WithCancel(parentCtx)
	s.taskCancels.Store(t.ID, queueCancel)

	s.safeGo(fmt.Sprintf("local_extract_%d", t.ID), func() {
		taskID, pickcode, fid, sourceCID, fileName, explicitPwd, triggerName, sevenBin := t.ID, pickcode, strings.TrimSpace(p.FID), strings.TrimSpace(p.SourceCID), name, strings.TrimSpace(p.ExplicitPassword), trigger, bin
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("loom local_extract panic (task #%d): %v\n%s", taskID, rec, string(debug.Stack()))
				_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued", "running"}, "failed", "local_extract", fmt.Sprintf("本地解压发生异常：%v", rec))
				s.store.AppendLog(context.Background(), "extract", "error", fmt.Sprintf("本地解压异常恢复（#%d）：%v", taskID, rec))
				s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "本地解压异常：" + fileName})
			}
			s.taskCancels.Delete(taskID)
			queueCancel()
			<-s.localExtractSem
		}()

		s.localExtractMu.Lock()
		defer s.localExtractMu.Unlock()
		if queueCtx.Err() != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued", "running"}, "failed", "local_extract", "本地解压已取消")
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "本地解压已取消：" + fileName})
			return
		}
		// Start execution timeout only after acquiring the local extract lock so queued tasks never time out while waiting.
		bgCtx, runCancel := context.WithTimeout(queueCtx, 20*time.Minute)
		defer runCancel()
		claimed, _ := s.store.TransitionTaskStatus(context.Background(), taskID, []string{"queued"}, "running", "local_extract", "正在从 115 流式拉取并执行单线程本地解压...")
		if !claimed {
			return
		}

		cacheRoot := s.effectiveWorkCacheDir(bgCtx)
		baseOut := s.effectiveLocalExtractBaseDir(bgCtx)
		if err := s.checkFreeSpaceWithReserve(bgCtx, cacheRoot, 0, "暂存盘"); err != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", humanizeError(err))
			s.store.AppendLog(bgCtx, "extract", "error", err.Error())
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: humanizeError(err)})
			return
		}
		if err := s.checkFreeSpaceWithReserve(bgCtx, baseOut, 0, "本地解压输出盘"); err != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", humanizeError(err))
			s.store.AppendLog(bgCtx, "extract", "error", err.Error())
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: humanizeError(err)})
			return
		}

		tmpDir := filepath.Join(cacheRoot, fmt.Sprintf("extract-%d", time.Now().UnixNano()))
		_ = os.MkdirAll(tmpDir, 0o755)
		// Immediately purge downloaded temp archive & staging directory when finished!
		defer os.RemoveAll(tmpDir)

		if err := s.gateway.Acquire(bgCtx, p115.P1ActiveTask); err != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", humanizeErrorText("限流中止："+err.Error()))
			return
		}
		dl, err := client.DownloadURL(bgCtx, pickcode)
		if err != nil || dl.URL == "" {
			errStr := "获取 115 直链失败"
			if err != nil {
				errStr = humanizeErrorText(errStr + "：" + err.Error())
			}
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", errStr)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: errStr})
			return
		}

		dlReq, err := http.NewRequestWithContext(bgCtx, http.MethodGet, dl.URL, nil)
		if err != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", humanizeError(err))
			return
		}
		for k, v := range dl.Headers {
			dlReq.Header.Set(k, v)
		}
		resp, err := s.localDownloadClient.Do(dlReq)
		if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if resp != nil {
				resp.Body.Close()
			}
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", "流式下载原包失败")
			return
		}
		if resp.ContentLength > 0 {
			if spErr := s.checkFreeSpaceWithReserve(bgCtx, cacheRoot, uint64(resp.ContentLength), "暂存盘"); spErr != nil {
				resp.Body.Close()
				_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", humanizeError(spErr))
				s.store.AppendLog(bgCtx, "extract", "error", spErr.Error())
				return
			}
		}
		localArchive := filepath.Join(tmpDir, filepath.Base(fileName))
		outFile, err := os.Create(localArchive)
		if err != nil {
			resp.Body.Close()
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", humanizeError(err))
			return
		}
		bufPtr := downloadBufPool.Get().(*[]byte)
		written, copyErr := io.CopyBuffer(outFile, io.LimitReader(resp.Body, extract.DefaultMaxBytes+1), *bufPtr)
		downloadBufPool.Put(bufPtr)
		outFile.Close()
		resp.Body.Close()
		if copyErr != nil {
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", humanizeErrorText("写入临时缓存失败："+copyErr.Error()))
			return
		}
		if written > extract.DefaultMaxBytes {
			msg := fmt.Sprintf("压缩包体积超过本地解压上限（%d GiB），已中止下载", extract.DefaultMaxBytes/(1024*1024*1024))
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", msg)
			s.store.AppendLog(bgCtx, "extract", "error", msg+"："+fileName)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
			s.notifyEventFields(bgCtx, "failed", notifyMessage{Icon: "❌", Title: "本地解压失败", Fields: []notifyField{
				{Label: "文件", Value: fileName, Code: true},
				{Label: "失败原因", Value: msg, Code: true},
			}})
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

		res, exErr := s.localExtractEngine.Extract(bgCtx, extract.Options{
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
			msg := humanizeErrorText("本地 7z 解压失败：" + exErr.Error())
			_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "failed", "local_extract", msg)
			s.store.AppendLog(bgCtx, "extract", "error", msg)
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
			s.notifyEventFields(bgCtx, "failed", notifyMessage{Icon: "❌", Title: "本地解压失败", Fields: []notifyField{
				{Label: "文件", Value: fileName, Code: true},
				{Label: "失败原因", Value: humanizeError(exErr)},
			}})
			return
		}

		if len(res.Files) > 0 {
			if origFID := strings.TrimSpace(fid); origFID != "" && strings.TrimSpace(sourceCID) != "" {
				s.handlePostExtractOriginal(bgCtx, worker.TaskItem{
					ID:        taskID,
					Kind:      "extract",
					Title:     "本地 7z 兜底：" + fileName,
					SourceURI: pickcode + "|" + origFID + "|" + strings.TrimSpace(sourceCID),
				})
			}
		}
		manifestID := ""
		if len(res.Files) > 0 {
			manifestID = s.emitLocalHandoffManifest(bgCtx, taskID, triggerName, fileName, 1, written, string(extract.RouteLocal7zz), dateDir, res, unpackCfg.OriginalAction)
		}
		handoffNote := ""
		if manifestID != "" {
			handoffNote = " · 交接清单：" + manifestID
		}
		aliasOut := s.toAliasLocalRef(bgCtx, res.OutputPath)
		msg := fmt.Sprintf("本地 7z 解压完成（共 %d 个文件，已自动清理临时缓存），输出：%s%s", len(res.Files), aliasOut, handoffNote)
		_, _ = s.store.TransitionTaskStatus(context.Background(), taskID, []string{"running"}, "done", "done", msg)
		s.store.AppendLog(bgCtx, "extract", "info", msg)
		// Notify after the task is durably done; manifestID may be empty when
		// handoff is disabled (notify still queues the task in Sorter inbox).
		if len(res.Files) > 0 && !strings.HasPrefix(aliasOut, "unsupported:/") {
			s.notifySorterLocalDone(bgCtx, taskID, fileName, manifestID, aliasOut)
		}
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: msg})
		s.notifyEventFields(bgCtx, "done", notifyMessage{Icon: "📦", Title: "本地解压完成", Fields: []notifyField{
			{Label: "文件", Value: fileName, Code: true},
			{Label: "输出", Value: aliasOut, Code: true},
			{Label: "文件数", Value: fmt.Sprintf("%d", len(res.Files))},
		}})
	})

	return t, http.StatusAccepted, nil
}

// handleLocalExtract streams an archive from 115 via a pooled 1MiB buffer and runs single-threaded 7-Zip fallback, purging temp cache on exit.
func (s *Server) handleLocalExtract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pickcode  string `json:"pickcode"`
		FID       string `json:"fid"`
		SourceCID string `json:"source_cid"`
		FileName  string `json:"file_name"`
		Password  string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
		return
	}
	t, code, err := s.enqueueLocalExtractFrom115(r.Context(), localExtract115Params{
		Pickcode:         req.Pickcode,
		FID:              req.FID,
		SourceCID:        req.SourceCID,
		FileName:         req.FileName,
		ExplicitPassword: req.Password,
		Trigger:          "manual",
	})
	if err != nil {
		writeJSON(w, code, map[string]any{"error": humanizeError(err)})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": t.ID})
}
