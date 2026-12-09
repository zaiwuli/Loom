package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
	TaskDetailDefault string
	TaskDetailDateFmt string
	EmitLogAndEvent   bool
}

type cloudExtractError struct {
	HTTPStatus    int
	ExtractStatus string
	Message       string
}

func (e *cloudExtractError) Error() string { return e.Message }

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

// scanCloudArchivesShallow discovers primary archives in targetCID up to maxDepth/maxDirs
// using pure extraction heuristics.
func (s *Server) scanCloudArchivesShallow(ctx context.Context, targetCID string, prio p115.Priority, maxDepth, maxDirs int) ([]cloudArchiveCandidate, []p115.CloudFile, error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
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
			page, err := client.Files(ctx, cur.cid, offset)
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
					visited[f.FID] = true
					queue = append(queue, node{cid: f.FID, depth: cur.depth + 1})
				}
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

func (s *Server) startCloudExtract(ctx context.Context, p cloudExtractParams) (string, error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return "", &cloudExtractError{HTTPStatus: http.StatusPreconditionFailed, Message: "请先配置 115 Cookie"}
	}
	if !s.cloudExtractMu.TryLock() {
		return "", &cloudExtractError{HTTPStatus: http.StatusConflict, Message: "当前已有云端解压任务在排队执行，请等待完成后再提交"}
	}
	defer s.cloudExtractMu.Unlock()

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
			return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
		}
		st, err = client.PrepareExtract(ctx, p.Pickcode, pwd)
		if err != nil {
			return "", &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: "提交云解压预处理失败：" + err.Error()}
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
				return "", &cloudExtractError{HTTPStatus: http.StatusRequestTimeout, Message: "请求已取消"}
			case <-time.After(wait):
			}
			if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
			}
			st, err = client.InspectExtract(ctx, p.Pickcode)
			if err != nil {
				return "", &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: "查询云解压预处理状态失败：" + err.Error()}
			}
		}
		if st == "success" || st == "failed" {
			break
		}
	}
	if st == "password" {
		return "", &cloudExtractError{HTTPStatus: http.StatusUnprocessableEntity, ExtractStatus: st, Message: "压缩包需要密码或密码错误"}
	}
	if st == "failed" {
		return "", &cloudExtractError{HTTPStatus: http.StatusUnprocessableEntity, ExtractStatus: st, Message: "115 云端解压预处理失败（格式不支持或包已损坏）"}
	}
	if st != "success" {
		return "", &cloudExtractError{HTTPStatus: http.StatusGatewayTimeout, ExtractStatus: st, Message: "115 云端准备解压超时，请稍后重试"}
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
			return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
		}
		if dateCID, derr := client.EnsureFolder(ctx, targetCID, today); derr == nil && dateCID != "" {
			targetCID = dateCID
			dateLabel = today
		}
	}

	if err := s.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
		return "", &cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: err.Error()}
	}
	extractID, err := client.StartExtract(ctx, p.Pickcode, targetCID)
	if err != nil {
		return "", &cloudExtractError{HTTPStatus: http.StatusBadGateway, Message: "启动云端解压失败：" + err.Error()}
	}

	detailMsg := p.TaskDetailDefault
	if dateLabel != "" && p.TaskDetailDateFmt != "" {
		detailMsg = fmt.Sprintf(p.TaskDetailDateFmt, dateLabel)
	}
	taskTitle := strings.TrimSpace(p.FileName)
	if taskTitle == "" {
		taskTitle = p.Pickcode
	}
	sourceMeta := p.Pickcode
	if strings.TrimSpace(p.FID) != "" && strings.TrimSpace(p.SourceCID) != "" {
		sourceMeta = fmt.Sprintf("%s|%s|%s", p.Pickcode, strings.TrimSpace(p.FID), strings.TrimSpace(p.SourceCID))
		if dateLabel != "" || strings.TrimSpace(p.Trigger) != "" {
			sourceMeta = fmt.Sprintf("%s|%s|%s|%s|%s", p.Pickcode, strings.TrimSpace(p.FID), strings.TrimSpace(p.SourceCID), dateLabel, strings.TrimSpace(p.Trigger))
		}
	}
	_, _ = s.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: sourceMeta,
		Identity:  extractID,
		Title:     fmt.Sprintf("云端解压：%s", taskTitle),
		Status:    "running",
		Stage:     "extract_poll",
		Detail:    detailMsg,
		TargetCID: targetCID,
	})
	if p.EmitLogAndEvent {
		s.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("已提交 115 云端解压任务（extract_id=%s）", extractID))
		s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交 115 云端解压任务，后台自动追踪进度"})
	}
	return extractID, nil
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	req.Pickcode = strings.TrimSpace(req.Pickcode)
	if req.Pickcode == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少 pickcode"})
		return
	}
	extractID, err := s.startCloudExtract(r.Context(), cloudExtractParams{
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
			payload := map[string]any{"error": ce.Message}
			if ce.ExtractStatus != "" {
				payload["status"] = ce.ExtractStatus
			}
			writeJSON(w, ce.HTTPStatus, payload)
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "extract_id": extractID})
}
