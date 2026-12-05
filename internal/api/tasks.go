package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/links"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

const offlineBatchSize = 10

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListTasks(r.Context(), 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleSubmitMagnets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text      string `json:"text"`
		TargetCID string `json:"target_cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	extracted, parseErrs, err := links.Extract(req.Text)
	if err != nil || len(extracted) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未识别到有效的磁力链、电驴或下载链接"})
		return
	}

	s.mu.RLock()
	client := s.client
	defaultCID := s.p115.CloudRootCID
	s.mu.RUnlock()

	targetCID := strings.TrimSpace(req.TargetCID)
	if targetCID == "" {
		targetCID = strings.TrimSpace(defaultCID)
	}
	if targetCID == "" {
		targetCID = "0"
	}

	created := make([]storage.Task, 0, len(extracted))
	skipped := 0
	toSubmit := make([]storage.Task, 0, len(extracted))
	seen := make(map[string]bool, len(extracted))

	for _, lk := range extracted {
		ident := lk.InfoHash
		if ident == "" {
			ident = lk.Identity
		}
		if ident != "" && seen[ident] {
			skipped++
			continue
		}
		if ident != "" {
			seen[ident] = true
			existing, findErr := s.store.FindActiveTaskByIdentity(r.Context(), ident)
			if findErr == nil && existing != nil {
				skipped++
				continue
			}
		}

		title := strings.TrimSpace(lk.Name)
		if title == "" {
			title = lk.Original
			if len(title) > 80 {
				title = title[:80] + "…"
			}
		}

		status := "queued"
		detail := "已加入离线队列"
		if client == nil {
			status = "paused"
			detail = "尚未配置 115 Cookie，配置后可点击续跑提交离线"
		}

		t, createErr := s.store.CreateTask(r.Context(), storage.Task{
			Kind:      lk.Kind,
			SourceURI: lk.Original,
			Identity:  ident,
			Title:     title,
			Status:    status,
			Stage:     "offline_submit",
			Detail:    detail,
			TargetCID: targetCID,
		})
		if createErr != nil {
			// Concurrent duplicate hit on partial unique index counts as skipped.
			if strings.Contains(strings.ToLower(createErr.Error()), "unique") {
				skipped++
			}
			continue
		}
		created = append(created, t)
		if client != nil {
			toSubmit = append(toSubmit, t)
		}
	}

	// 115 SubmitOffline enforces a strict 10-link batch limit; chunk cleanly.
	submitted := 0
	if client != nil && len(toSubmit) > 0 {
		for start := 0; start < len(toSubmit); start += offlineBatchSize {
			end := start + offlineBatchSize
			if end > len(toSubmit) {
				end = len(toSubmit)
			}
			batch := toSubmit[start:end]
			rawLinks := make([]string, 0, len(batch))
			for _, t := range batch {
				rawLinks = append(rawLinks, t.SourceURI)
			}
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				for _, t := range batch {
					_ = s.store.UpdateTaskStatus(r.Context(), t.ID, "paused", "offline_submit", "网关冷却中，请稍后点击续跑："+err.Error())
				}
				continue
			}
			if err := client.SubmitOffline(r.Context(), rawLinks, targetCID); err != nil {
				for _, t := range batch {
					_ = s.store.UpdateTaskStatus(r.Context(), t.ID, "failed", "offline_submit", "115 离线提交失败："+err.Error())
				}
				continue
			}
			submitted += len(batch)
			for _, t := range batch {
				_ = s.store.UpdateTaskStatus(r.Context(), t.ID, "running", "offline_poll", "已提交至 115 云端离线，等待拉取状态")
			}
		}
	}

	msg := fmt.Sprintf("导入 %d 条链接（提交 115：%d，重复跳过：%d）", len(created), submitted, skipped)
	s.store.AppendLog(r.Context(), "tasks", "info", msg)
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: msg})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"created":      len(created),
		"submitted":    submitted,
		"skipped":      skipped,
		"parse_errors": len(parseErrs),
	})
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task id"})
		return
	}
	t, err := s.store.GetTask(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}
	ok, err := s.store.TransitionTaskStatus(r.Context(), id, []string{"queued", "running", "paused", "failed"}, "canceled", "canceled", "用户手动取消")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前任务状态不允许取消"})
		return
	}
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 已取消", id)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResumeTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid task id"})
		return
	}
	t, err := s.store.GetTask(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if t == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}
	if t.Kind != "magnet" && t.Kind != "ed2k" && t.Kind != "http" && t.Kind != "https" && t.Kind != "ftp" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "该类型任务暂不支持离线续跑"})
		return
	}

	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie 后再续跑"})
		return
	}

	// Atomically claim paused/failed -> queued to prevent duplicate concurrent submissions.
	claimed, err := s.store.TransitionTaskStatus(r.Context(), id, []string{"paused", "failed"}, "queued", "offline_submit", "正在重新提交 115 离线...")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !claimed {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "任务已在执行中或已结束，无需重复续跑"})
		return
	}

	if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
		_ = s.store.UpdateTaskStatus(r.Context(), id, "paused", "offline_submit", "网关冷却中，请稍后重试："+err.Error())
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
		return
	}
	if err := client.SubmitOffline(r.Context(), []string{t.SourceURI}, t.TargetCID); err != nil {
		_ = s.store.UpdateTaskStatus(r.Context(), id, "failed", "offline_submit", "续跑提交失败："+err.Error())
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	_ = s.store.UpdateTaskStatus(r.Context(), id, "running", "offline_poll", "已重新提交至 115 云端离线")
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 已续跑提交", id)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
