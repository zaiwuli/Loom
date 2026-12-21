package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

type cloudExtractParams struct {
	Pickcode          string
	FID               string
	SourceCID         string
	FileName          string
	Trigger           string
	ExplicitPassword  string
	OutputCID         string
	FallbackToSource  bool
	SkipIfDone        bool
	TaskDetailDefault string
	TaskDetailDateFmt string
	EmitLogAndEvent   bool
}

type cloudExtractSubmitResult struct {
	ExtractID string
	SourceURI string
	TargetCID string
	DateLabel string
	DetailMsg string
}

type cloudExtractEnqueueResult struct {
	TaskID  int64
	Deduped bool
}

type cloudExtractError struct {
	HTTPStatus    int
	ExtractStatus string
	Message       string
	Retryable     bool
	Cause         error
}

func (e *cloudExtractError) Error() string { return e.Message }
func (e *cloudExtractError) Unwrap() error { return e.Cause }

type cloudArchiveCandidate struct {
	FID         string
	Pickcode    string
	SourceCID   string
	Name        string
	Size        int64
	VolumeCount int
	Route       extract.RouteKind
	Reason      string
}

// sortCloudSubdirsNewestDateFirst orders YYYY-MM-DD date folders newest-first so bounded
// BFS scans always visit the most recent offline/extract date folders before older ones.
func sortCloudSubdirsNewestDateFirst(dirs []p115.CloudFile) {
	if len(dirs) <= 1 {
		return
	}
	sort.SliceStable(dirs, func(i, j int) bool {
		di := isDateFolderName(dirs[i].Name)
		dj := isDateFolderName(dirs[j].Name)
		if di && dj {
			return strings.TrimSpace(dirs[i].Name) > strings.TrimSpace(dirs[j].Name)
		}
		if di != dj {
			return di
		}
		return false
	})
}

// scanCloudArchivesShallow discovers primary archives in targetCID up to maxDepth/maxDirs
// using pure extraction heuristics.
func (s *Server) scanCloudArchivesShallow(ctx context.Context, targetCID string, prio p115.Priority, maxDepth, maxDirs int) ([]cloudArchiveCandidate, []p115.CloudFile, error) {
	ops := s.getLinkP115Ops()
	if ops == nil {
		return nil, nil, fmt.Errorf("未连接 115")
	}
	if strings.TrimSpace(targetCID) == "" {
		targetCID = "0"
	}
	if maxDepth < 0 {
		maxDepth = 0
	}
	if maxDirs <= 0 {
		maxDirs = 12
	}

	unpackCfg := s.loadUnpackConfig(ctx)
	type node struct {
		cid   string
		depth int
	}
	queue := []node{{cid: targetCID, depth: 0}}
	visited := map[string]bool{targetCID: true}
	seenPickcodes := map[string]bool{}
	var out []cloudArchiveCandidate
	var topDirs []p115.CloudFile
	dirsVisited := 0

	for len(queue) > 0 && dirsVisited < maxDirs {
		if ctx.Err() != nil {
			break
		}
		cur := queue[0]
		queue = queue[1:]
		dirsVisited++

		var files []p115.CloudFile
		offset := 0
		for pageIdx := 0; pageIdx < 10; pageIdx++ {
			if err := s.gateway.Acquire(ctx, prio); err != nil {
				return out, topDirs, err
			}
			page, err := ops.Files(ctx, cur.cid, offset)
			if err != nil {
				if dirsVisited == 1 || p115.IsFatalRiskError(err) {
					return out, topDirs, err
				}
				break
			}
			files = append(files, page.Files...)
			if page.NextOffset == nil || *page.NextOffset <= offset {
				break
			}
			offset = *page.NextOffset
		}

		siblings := make([]string, 0, len(files))
		subdirs := make([]p115.CloudFile, 0, 8)
		for _, f := range files {
			if !f.IsDir {
				siblings = append(siblings, f.Name)
			} else {
				if cur.depth == 0 {
					topDirs = append(topDirs, f)
				}
				if f.Name == "原包留存" || strings.HasPrefix(f.Name, ".") {
					continue
				}
				if cur.depth < maxDepth && f.FID != "" && !visited[f.FID] {
					subdirs = append(subdirs, f)
				}
			}
		}
		sortCloudSubdirsNewestDateFirst(subdirs)
		for _, f := range subdirs {
			if !visited[f.FID] {
				visited[f.FID] = true
				queue = append(queue, node{cid: f.FID, depth: cur.depth + 1})
			}
		}

		for _, f := range files {
			if f.IsDir || !extract.IsPrimaryArchiveName(f.Name) || f.Pickcode == "" || seenPickcodes[f.Pickcode] {
				continue
			}
			seenPickcodes[f.Pickcode] = true
			isSplit, volCnt, missWarn := extract.InspectCloudVolumeSiblings(f.Name, siblings)
			dec := extract.DecideRoute(extract.RouteInput{
				Filename:            f.Name,
				SizeBytes:           f.Size,
				IsSplitVolume:       isSplit,
				MissingVolumeReason: missWarn,
				PasswordCandidates:  len(unpackCfg.Passwords),
				HasDirectURL:        false,
			})
			out = append(out, cloudArchiveCandidate{
				FID:         f.FID,
				Pickcode:    f.Pickcode,
				SourceCID:   cur.cid,
				Name:        f.Name,
				Size:        f.Size,
				VolumeCount: volCnt,
				Route:       dec.Route,
				Reason:      dec.Reason,
			})
		}
	}

	return out, topDirs, nil
}

func buildCloudExtractSourceMeta(pickcode, fid, sourceCID, dateLabel, trigger string) string {
	pickcode = strings.TrimSpace(pickcode)
	fid = strings.TrimSpace(fid)
	sourceCID = strings.TrimSpace(sourceCID)
	dateLabel = strings.TrimSpace(dateLabel)
	trigger = strings.TrimSpace(trigger)
	if fid != "" || sourceCID != "" || dateLabel != "" || trigger != "" {
		return fmt.Sprintf("%s|%s|%s|%s|%s", pickcode, fid, sourceCID, dateLabel, trigger)
	}
	return pickcode
}

func (s *Server) wakeCloudExtractQueue() {
	if s.cloudExtractWake == nil {
		return
	}
	select {
	case s.cloudExtractWake <- struct{}{}:
	default:
	}
}

func (s *Server) setCloudExtractBackoff(d time.Duration) {
	s.cloudExtractBackoffMu.Lock()
	s.cloudExtractBackoffUntil = time.Now().Add(d)
	s.cloudExtractBackoffMu.Unlock()
}

func (s *Server) isCloudExtractBackedOff() bool {
	s.cloudExtractBackoffMu.Lock()
	until := s.cloudExtractBackoffUntil
	s.cloudExtractBackoffMu.Unlock()
	return !until.IsZero() && time.Now().Before(until)
}

func (s *Server) clearCloudExtractBackoff() {
	s.cloudExtractBackoffMu.Lock()
	s.cloudExtractBackoffUntil = time.Time{}
	s.cloudExtractBackoffMu.Unlock()
}

// enqueueCloudExtract persists a 115 cloud extraction into the FIFO queue so multiple
// archives are extracted strictly one-at-a-time without hitting 115 error 51012.
func (s *Server) enqueueCloudExtract(ctx context.Context, p cloudExtractParams) (cloudExtractEnqueueResult, error) {
	if s.cloudExtractSubmitter == nil {
		s.mu.RLock()
		client := s.client
		s.mu.RUnlock()
		if client == nil {
			return cloudExtractEnqueueResult{}, &cloudExtractError{HTTPStatus: http.StatusPreconditionFailed, Message: "请先配置 115 Cookie"}
		}
	}
	p.Pickcode = strings.TrimSpace(p.Pickcode)
	if p.Pickcode == "" {
		return cloudExtractEnqueueResult{}, &cloudExtractError{HTTPStatus: http.StatusBadRequest, Message: "缺少 pickcode"}
	}
	p.FID = strings.TrimSpace(p.FID)
	p.SourceCID = strings.TrimSpace(p.SourceCID)
	p.FileName = strings.TrimSpace(p.FileName)
	p.Trigger = strings.TrimSpace(p.Trigger)
	p.OutputCID = strings.TrimSpace(p.OutputCID)

	s.cloudExtractMu.Lock()
	var existing *storage.Task
	var err error
	if p.SkipIfDone {
		existing, err = s.store.FindCompletedOrActiveCloudExtractByPickcode(ctx, p.Pickcode)
	} else {
		existing, err = s.store.FindActiveCloudExtractByPickcode(ctx, p.Pickcode)
	}
	if err != nil {
		s.cloudExtractMu.Unlock()
		return cloudExtractEnqueueResult{}, &cloudExtractError{HTTPStatus: http.StatusInternalServerError, Message: humanizeErrorText("查询云解压队列失败：" + err.Error()), Cause: err}
	}
	if existing != nil {
		s.cloudExtractMu.Unlock()
		return cloudExtractEnqueueResult{TaskID: existing.ID, Deduped: true}, nil
	}

	taskTitle := p.FileName
	if taskTitle == "" {
		taskTitle = p.Pickcode
	}
	sourceMeta := buildCloudExtractSourceMeta(p.Pickcode, p.FID, p.SourceCID, "", p.Trigger)
	created, err := s.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: sourceMeta,
		Identity:  "",
		Title:     fmt.Sprintf("云端解压：%s", taskTitle),
		Status:    "queued",
		Stage:     "cloud_extract_queue",
		Detail:    "已加入 115 云端解压队列，等待依次执行",
		TargetCID: p.OutputCID,
	})
	if err != nil {
		s.cloudExtractMu.Unlock()
		return cloudExtractEnqueueResult{}, &cloudExtractError{HTTPStatus: http.StatusInternalServerError, Message: humanizeErrorText("创建云解压排队任务失败：" + err.Error()), Cause: err}
	}
	s.cloudExtractParams.Store(created.ID, p)
	s.cloudExtractMu.Unlock()

	if p.EmitLogAndEvent {
		s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("已加入 115 云端解压队列：%s（任务 #%d）", taskTitle, created.ID))
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("已加入 115 云端解压队列：%s", taskTitle)})
	}
	s.wakeCloudExtractQueue()
	return cloudExtractEnqueueResult{TaskID: created.ID, Deduped: false}, nil
}

func (s *Server) startCloudExtractQueueWorker(ctx context.Context) {
	s.safeGo("cloud_extract_queue_worker", func() {
		s.processCloudExtractQueueOnce(ctx)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.cloudExtractWake:
				s.processCloudExtractQueueOnce(ctx)
			case <-ticker.C:
				s.processCloudExtractQueueOnce(ctx)
			}
		}
	})
}

func (s *Server) resolveCloudExtractParams(t *storage.Task) cloudExtractParams {
	if raw, ok := s.cloudExtractParams.Load(t.ID); ok {
		if p, ok := raw.(cloudExtractParams); ok {
			return p
		}
	}
	parts := strings.Split(t.SourceURI, "|")
	p := cloudExtractParams{
		OutputCID:         strings.TrimSpace(t.TargetCID),
		FileName:          strings.TrimPrefix(strings.TrimSpace(t.Title), "云端解压："),
		TaskDetailDefault: "115 云端解压进行中，后台将自动同步完成状态",
		TaskDetailDateFmt: "115 云端解压至 %s 日期目录，后台自动追踪进度",
	}
	if len(parts) >= 1 {
		p.Pickcode = strings.TrimSpace(parts[0])
	}
	if len(parts) >= 2 {
		p.FID = strings.TrimSpace(parts[1])
	}
	if len(parts) >= 3 {
		p.SourceCID = strings.TrimSpace(parts[2])
	}
	if len(parts) >= 5 {
		p.Trigger = strings.TrimSpace(parts[4])
	}
	switch p.Trigger {
	case "bark":
		p.FallbackToSource = true
		p.TaskDetailDefault = "Bark 联动触发 115 云端解压，后台自动追踪进度"
		p.TaskDetailDateFmt = "Bark 联动解压至 %s 日期目录，后台自动追踪进度"
	case "offline_chain":
		p.FallbackToSource = true
		p.TaskDetailDefault = "离线完成后自动接力 115 云端解压，后台自动追踪进度"
		p.TaskDetailDateFmt = "离线接力解压至 %s 日期目录，后台自动追踪进度"
	default:
		if p.Trigger == "" {
			p.Trigger = "manual"
		}
	}
	return p
}

func isRetryableCloudExtractError(err error) bool {
	if err == nil {
		return false
	}
	var ce *cloudExtractError
	if errors.As(err, &ce) && ce.Retryable {
		return true
	}
	var ae *p115.AdapterError
	if errors.As(err, &ae) {
		if strings.TrimSpace(ae.RemoteCode) == "51012" || ae.Code == "REMOTE_RATE_LIMIT" {
			return true
		}
	}
	msg := err.Error()
	return strings.Contains(msg, "51012") || strings.Contains(msg, "已有文件正在解压中")
}

func (s *Server) processCloudExtractQueueOnce(ctx context.Context) {
	for i := 0; i < 20; i++ {
		if ctx.Err() != nil {
			return
		}
		if s.isCloudExtractBackedOff() {
			return
		}
		if s.cloudExtractSubmitter == nil {
			s.mu.RLock()
			client := s.client
			s.mu.RUnlock()
			if client == nil {
				return
			}
		}
		busy, err := s.store.HasRunningCloudExtractTask(ctx)
		if err != nil || busy {
			return
		}
		task, err := s.store.NextQueuedCloudExtractTask(ctx)
		if err != nil || task == nil {
			return
		}
		claimed, err := s.store.TransitionTaskStatus(ctx, task.ID, []string{"queued"}, "running", "cloud_extract_queue", "正在向 115 提交云端解压...")
		if err != nil || !claimed {
			continue
		}
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("开始提交云端解压：%s", task.Title)})

		p := s.resolveCloudExtractParams(task)
		subCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		s.taskCancels.Store(task.ID, cancel)

		submitFn := s.submitCloudExtractTo115
		if s.cloudExtractSubmitter != nil {
			submitFn = s.cloudExtractSubmitter
		}
		res, subErr := submitFn(subCtx, p)
		subErrCtx := subCtx.Err()
		userCanceled := errors.Is(subErrCtx, context.Canceled) && ctx.Err() == nil
		timedOut := errors.Is(subErrCtx, context.DeadlineExceeded)
		cancel()
		s.taskCancels.Delete(task.ID)

		if subErr == nil {
			s.cloudExtractParams.Delete(task.ID)
			s.clearCloudExtractBackoff()
			ok, _ := s.store.ActivateCloudExtractTask(ctx, task.ID, res.ExtractID, res.SourceURI, res.TargetCID, res.DetailMsg)
			if ok {
				s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("已启动 115 云端解压：%s（extract_id=%s）", task.Title, res.ExtractID))
				s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("已启动 115 云端解压：%s", task.Title)})
			}
			// Only one cloud extract can run on 115 at a time; wait for Poller completion to wake next.
			return
		}

		// If the user explicitly canceled this task while submitting, move on to the next queued task.
		if userCanceled {
			s.cloudExtractParams.Delete(task.ID)
			continue
		}
		if timedOut {
			subErr = &cloudExtractError{
				HTTPStatus: http.StatusGatewayTimeout,
				Message:    "提交 115 云端解压超时（2 分钟），将稍后自动重试",
				Retryable:  true,
				Cause:      subErr,
			}
		}

		if isRetryableCloudExtractError(subErr) {
			const maxCloudExtractRetries = 30
			retries := 1
			if prev, ok := s.cloudExtractRetries.Load(task.ID); ok {
				if n, ok := prev.(int); ok {
					retries = n + 1
				}
			}
			if retries <= maxCloudExtractRetries {
				s.cloudExtractRetries.Store(task.ID, retries)
				retryDetail := fmt.Sprintf("115 云端正有其他解压任务进行中，排队等待自动重试（第 %d/%d 次）", retries, maxCloudExtractRetries)
				if !strings.Contains(subErr.Error(), "51012") && !strings.Contains(subErr.Error(), "已有文件正在解压中") {
					retryDetail = fmt.Sprintf("115 接口暂时受限，排队等待自动重试（第 %d/%d 次）：%s", retries, maxCloudExtractRetries, humanizeError(subErr))
				}
				_, _ = s.store.TransitionTaskStatus(ctx, task.ID, []string{"running"}, "queued", "cloud_extract_queue", retryDetail)
				s.setCloudExtractBackoff(20 * time.Second)
				s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云端解压排队等待重试（%s）：%v", task.Title, subErr))
				s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: retryDetail})
				return
			}
			s.cloudExtractRetries.Delete(task.ID)
			subErr = &cloudExtractError{
				HTTPStatus: http.StatusGatewayTimeout,
				Message:    fmt.Sprintf("云端解压重试超过上限（%d 次）：%v", maxCloudExtractRetries, subErr),
			}
		}
		s.cloudExtractRetries.Delete(task.ID)

		s.cloudExtractParams.Delete(task.ID)
		failDetail := humanizeError(subErr)
		shouldFallback := true
		var ce *cloudExtractError
		if errors.As(subErr, &ce) && ce.ExtractStatus == "password" {
			unpackCfg := s.loadUnpackConfig(ctx)
			shouldFallback = len(unpackCfg.Passwords) > extract.Cloud115MaxPasswordTries
		}
		if shouldFallback {
			if localID, ok := s.tryFallbackCloudToLocalExtract(ctx, p, "云端解压失败自动兜底"); ok {
				failDetail += fmt.Sprintf("（已自动转入本地 7zz 下载解压队列，任务 #%d）", localID)
			}
		}
		if ok, _ := s.store.TransitionTaskStatus(ctx, task.ID, []string{"running"}, "failed", "cloud_extract_queue", failDetail); ok {
			s.store.AppendLog(ctx, "extract", "error", fmt.Sprintf("云端解压提交失败（%s）：%s", task.Title, failDetail))
			s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压失败：%s", task.Title)})
			s.notifyEventFields(ctx, "failed", notifyMessage{Icon: "❌", Title: "云解压失败", Fields: []notifyField{
				{Label: "任务名称", Value: task.Title, Code: true},
				{Label: "失败原因", Value: failDetail},
			}})
		}
		// Continue immediately to the next queued archive so a bad archive does not block the queue.
	}
}

func (s *Server) tryFallbackCloudToLocalExtract(ctx context.Context, p cloudExtractParams, reason string) (int64, bool) {
	if strings.TrimSpace(p.Pickcode) == "" {
		return 0, false
	}
	localTask, code, err := s.enqueueLocalExtractFrom115(ctx, localExtract115Params{
		Pickcode:         p.Pickcode,
		FID:              p.FID,
		SourceCID:        p.SourceCID,
		FileName:         p.FileName,
		ExplicitPassword: p.ExplicitPassword,
		Trigger:          "cloud_fallback",
		Reason:           reason,
	})
	if err != nil {
		if code == http.StatusConflict && localTask.ID > 0 {
			return localTask.ID, true
		}
		s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云解压失败后转本地 7zz 兜底未触发（%s）：%v", p.FileName, err))
		return 0, false
	}
	s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("云解压失败，已自动转入本地 7zz 下载解压队列：%s（任务 #%d）", p.FileName, localTask.ID))
	return localTask.ID, true
}

func (s *Server) submitCloudExtractTo115(ctx context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusPreconditionFailed, Message: "请先配置 115 Cookie", Retryable: true}
	}

	unpackCfg := s.loadUnpackConfig(ctx)
	attempts := []string{p.ExplicitPassword}
	if p.ExplicitPassword == "" {
		for i, pwd := range unpackCfg.Passwords {
			if i >= extract.Cloud115MaxPasswordTries {
				break
			}
			attempts = append(attempts, pwd)
		}
	}

	var st string
	var err error
	for _, pwd := range attempts {
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: humanizeError(err), Retryable: true, Cause: err}
		}
		st, err = client.PrepareExtract(ctx, p.Pickcode, pwd)
		if err != nil {
			return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: humanizeErrorText("提交云解压预处理失败：" + err.Error()), Retryable: isRetryableCloudExtractError(err), Cause: err}
		}
		if st == "password" {
			continue
		}
		for _, wait := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
			if st == "success" || st == "password" || st == "failed" {
				break
			}
			select {
			case <-ctx.Done():
				return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusRequestTimeout, Message: "请求已取消", Cause: ctx.Err()}
			case <-time.After(wait):
			}
			if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: humanizeError(err), Retryable: true, Cause: err}
			}
			st, err = client.InspectExtract(ctx, p.Pickcode)
			if err != nil {
				return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: humanizeErrorText("查询云解压预处理状态失败：" + err.Error()), Retryable: isRetryableCloudExtractError(err), Cause: err}
			}
		}
		if st == "success" || st == "failed" {
			break
		}
	}
	if st == "password" {
		return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusUnprocessableEntity, ExtractStatus: st, Message: "压缩包需要密码或密码错误"}
	}
	if st == "failed" {
		return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusUnprocessableEntity, ExtractStatus: st, Message: "115 云端解压预处理失败（格式不支持或包已损坏）"}
	}
	if st != "success" {
		return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusGatewayTimeout, ExtractStatus: st, Message: "115 云端准备解压超时，请稍后重试", Retryable: true}
	}

	targetCID := strings.TrimSpace(p.OutputCID)
	if targetCID == "" || targetCID == "0" {
		if strings.TrimSpace(unpackCfg.ExtractOutputCID) != "" {
			targetCID = strings.TrimSpace(unpackCfg.ExtractOutputCID)
		} else if p.FallbackToSource && strings.TrimSpace(p.SourceCID) != "" {
			targetCID = strings.TrimSpace(p.SourceCID)
		}
	}
	if targetCID == "" {
		targetCID = "0"
	}
	dateLabel := ""
	if unpackCfg.OutputDateDir == nil || *unpackCfg.OutputDateDir {
		today := time.Now().Format("2006-01-02")
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: humanizeError(err), Retryable: true, Cause: err}
		}
		if dateCID, derr := client.EnsureFolder(ctx, targetCID, today); derr == nil && dateCID != "" {
			targetCID = dateCID
			dateLabel = today
		}
	}

	// Always create a dedicated folder named after the archive so extracted files never scatter into the parent/date dir.
	archiveFolderName := safeArchiveFolderName(p.FileName)
	if strings.TrimSpace(p.FileName) == "" {
		archiveFolderName = safeArchiveFolderName(p.Pickcode)
	}
	if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
		return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: humanizeError(err), Retryable: true, Cause: err}
	}
	archiveFolderCID, ferr := client.EnsureFolder(ctx, targetCID, archiveFolderName)
	if ferr != nil || archiveFolderCID == "" {
		msg := "创建同名解压目录失败"
		if ferr != nil {
			msg = humanizeErrorText(msg + "：" + ferr.Error())
		}
		return cloudExtractSubmitResult{}, &cloudExtractError{
			HTTPStatus: http.StatusBadGateway,
			Message:    msg,
			Retryable:  isRetryableCloudExtractError(ferr),
			Cause:      ferr,
		}
	}
	targetCID = archiveFolderCID

	if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
		return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: humanizeError(err), Retryable: true, Cause: err}
	}
	extractID, err := client.StartExtract(ctx, p.Pickcode, targetCID)
	if err != nil {
		return cloudExtractSubmitResult{}, &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: humanizeErrorText("启动云端解压失败：" + err.Error()), Retryable: isRetryableCloudExtractError(err), Cause: err}
	}

	detailMsg := p.TaskDetailDefault
	if dateLabel != "" && p.TaskDetailDateFmt != "" {
		detailMsg = fmt.Sprintf(p.TaskDetailDateFmt, dateLabel)
	}
	if detailMsg == "" {
		detailMsg = "115 云端解压进行中，后台将自动同步完成状态"
	}
	sourceMeta := buildCloudExtractSourceMeta(p.Pickcode, p.FID, p.SourceCID, dateLabel, p.Trigger)
	return cloudExtractSubmitResult{
		ExtractID: extractID,
		SourceURI: sourceMeta,
		TargetCID: targetCID,
		DateLabel: dateLabel,
		DetailMsg: detailMsg,
	}, nil
}

func (s *Server) handleCloudExtract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pickcode  string `json:"pickcode"`
		FID       string `json:"fid"`
		SourceCID string `json:"source_cid"`
		OutputCID string `json:"output_cid"`
		Password  string `json:"password"`
		FileName  string `json:"file_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
		return
	}
	req.Pickcode = strings.TrimSpace(req.Pickcode)
	if req.Pickcode == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少 pickcode"})
		return
	}
	res, err := s.enqueueCloudExtract(r.Context(), cloudExtractParams{
		Pickcode:          req.Pickcode,
		FID:               req.FID,
		SourceCID:         req.SourceCID,
		FileName:          req.FileName,
		Trigger:           "manual",
		ExplicitPassword:  req.Password,
		OutputCID:         req.OutputCID,
		TaskDetailDefault: "115 云端解压进行中，后台将自动同步完成状态",
		TaskDetailDateFmt: "115 云端解压至 %s 日期目录，后台自动追踪进度",
		EmitLogAndEvent:   true,
	})
	if err != nil {
		if ce, ok := err.(*cloudExtractError); ok {
			payload := map[string]any{"error": humanizeError(ce)}
			if ce.ExtractStatus != "" {
				payload["status"] = ce.ExtractStatus
			}
			writeJSON(w, ce.HTTPStatus, payload)
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": humanizeError(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"queued":  true,
		"task_id": res.TaskID,
		"deduped": res.Deduped,
	})
}

type cloudDirOps interface {
	Files(ctx context.Context, cid string, offset int) (p115.FilePage, error)
	Rename(ctx context.Context, parentCID, fid, newName string) error
	BatchMove(ctx context.Context, sourceCID string, fids []string, targetCID string) error
	BatchDelete(ctx context.Context, sourceCID string, fids []string) error
	InvalidateDirCache(cids ...string)
}

func (s *Server) listCloudDirEntries(ctx context.Context, ops cloudDirOps, cid string) ([]p115.CloudFile, bool, error) {
	var all []p115.CloudFile
	offset := 0
	for range 30 {
		if s.gateway != nil {
			if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				return nil, false, err
			}
		}
		page, err := ops.Files(ctx, cid, offset)
		if err != nil {
			return nil, false, err
		}
		all = append(all, page.Files...)
		if page.NextOffset == nil || *page.NextOffset <= offset {
			return all, false, nil
		}
		offset = *page.NextOffset
	}
	// Exceeded max page cap while more pages remain: report truncated so caller aborts safely.
	return all, true, nil
}

// squashCloudExtractRoot flattens redundant single-directory wrapper nesting inside
// the archive's dedicated output folder (e.g. ArchiveName/InnerDir/files -> ArchiveName/files).
func (s *Server) squashCloudExtractRoot(ctx context.Context, rootCID, taskTitle string) (int, error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return 0, nil
	}
	return s.squashCloudExtractRootWithOps(ctx, client, rootCID, taskTitle)
}

func (s *Server) squashCloudExtractRootWithOps(ctx context.Context, ops cloudDirOps, rootCID, taskTitle string) (int, error) {
	rootCID = strings.TrimSpace(rootCID)
	if ops == nil || rootCID == "" || rootCID == "0" {
		return 0, nil
	}
	ops.InvalidateDirCache(rootCID)

	curCID := rootCID
	var shellDirs []string
	outerShellName := ""
	var innerEntries []p115.CloudFile

	const maxDepth = 8
	for depth := 0; depth < maxDepth; depth++ {
		entries, truncated, err := s.listCloudDirEntries(ctx, ops, curCID)
		if err != nil {
			return 0, err
		}
		if truncated {
			s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云端解压提层已中止（%s）：目录项超过分页上限，为防误删已保留原目录结构", taskTitle))
			return 0, nil
		}
		if len(entries) == 1 && entries[0].IsDir && strings.TrimSpace(entries[0].FID) != "" {
			nextCID := strings.TrimSpace(entries[0].FID)
			if nextCID == curCID || nextCID == rootCID {
				break
			}
			if len(shellDirs) == 0 {
				outerShellName = strings.TrimSpace(entries[0].Name)
			}
			shellDirs = append(shellDirs, nextCID)
			curCID = nextCID
			ops.InvalidateDirCache(curCID)
			continue
		}
		innerEntries = entries
		break
	}

	if len(shellDirs) == 0 || len(innerEntries) == 0 {
		return 0, nil
	}

	// Guard against name collision between any inner item and the outer shell directory.
	if outerShellName != "" {
		hasCollision := false
		for _, item := range innerEntries {
			if strings.EqualFold(strings.TrimSpace(item.Name), outerShellName) {
				hasCollision = true
				break
			}
		}
		if hasCollision {
			if s.gateway != nil {
				if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
					return 0, err
				}
			}
			tmpName := fmt.Sprintf(".loom_shell_%d", time.Now().UnixNano())
			if err := ops.Rename(ctx, rootCID, shellDirs[0], tmpName); err != nil {
				s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云端解压提层重命名外层目录防碰撞失败（%s）：%v，已安全跳过提层", taskTitle, err))
				return 0, nil
			}
		}
	}

	fids := make([]string, 0, len(innerEntries))
	for _, item := range innerEntries {
		if fid := strings.TrimSpace(item.FID); fid != "" {
			fids = append(fids, fid)
		}
	}
	if len(fids) == 0 {
		return 0, nil
	}

	if s.gateway != nil {
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			return 0, err
		}
	}
	if err := ops.BatchMove(ctx, curCID, fids, rootCID); err != nil {
		return 0, err
	}

	// Re-verify the innermost directory is completely empty before deleting the outer shell.
	ops.InvalidateDirCache(curCID)
	remaining, remTrunc, remErr := s.listCloudDirEntries(ctx, ops, curCID)
	if remErr != nil || remTrunc || len(remaining) > 0 {
		s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云端解压提层后复核壳目录非空或查询失败（%s），为防误删已保留原壳目录", taskTitle))
		return len(fids), nil
	}

	if s.gateway != nil {
		if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
			s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云端解压提层后网关限流，暂不删除空壳目录（%s）：%v", taskTitle, err))
			return len(fids), nil
		}
	}
	if delErr := ops.BatchDelete(ctx, rootCID, []string{shellDirs[0]}); delErr != nil {
		s.store.AppendLog(ctx, "extract", "warn", fmt.Sprintf("云端解压提层后清理空壳目录失败（%s）：%v", taskTitle, delErr))
	}
	s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("云端解压已自动提层去套娃（%s）：将 %d 项内容提层至同名目录（移除 %d 层空壳）", taskTitle, len(fids), len(shellDirs)))
	return len(fids), nil
}
