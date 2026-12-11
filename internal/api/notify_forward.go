package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// linkNotifySendRequest is the structured payload Loom Sorter posts to
// POST /api/v1/link/notify-send so notifications go out through Loom's
// already-configured channels (Telegram/Webhook) instead of Sorter keeping
// its own notification configuration.
type linkNotifySendRequest struct {
	Source  string        `json:"source"`
	Event   string        `json:"event"`
	Level   string        `json:"level"` // done | failed | warn | info
	Title   string        `json:"title"`
	Summary string        `json:"summary"`
	Fields  []notifyField `json:"fields"`
	TaskID  int64         `json:"task_id"`
	PlanID  string        `json:"plan_id"`
	RunID   string        `json:"run_id"`
}

// handleLinkNotifySend forwards a Sorter-originated notification through
// Loom's configured channels. Authenticated by the link gate (enabled +
// pairing secret + JSON content type, fail-closed); dispatch itself is
// asynchronous via notifyEventFields.
func (s *Server) handleLinkNotifySend(w http.ResponseWriter, r *http.Request) {
	if !s.linkP115Gate(w, r, true) {
		return
	}
	var req linkNotifySendRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_JSON", false)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len([]rune(title)) > 120 {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_TITLE", false)
		return
	}
	if len(req.Fields) > 20 {
		writeLinkP115Status(w, http.StatusBadRequest, "TOO_MANY_FIELDS", false)
		return
	}
	level := strings.ToLower(strings.TrimSpace(req.Level))
	category := "done"
	switch level {
	case "", "info", "done", "success":
		category = "done"
		if level == "" {
			level = "info"
		}
	case "failed", "error", "warn", "warning":
		category = "failed"
	default:
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_LEVEL", false)
		return
	}
	fields := make([]notifyField, 0, len(req.Fields)+3)
	fields = append(fields, req.Fields...)
	hasLabel := func(label string) bool {
		for _, f := range fields {
			if strings.TrimSpace(f.Label) == label {
				return true
			}
		}
		return false
	}
	if req.TaskID > 0 && !hasLabel("任务ID") {
		fields = append(fields, notifyField{Label: "任务ID", Value: fmt.Sprintf("%d", req.TaskID), Code: true})
	}
	if pid := strings.TrimSpace(req.PlanID); pid != "" && !hasLabel("计划ID") {
		fields = append(fields, notifyField{Label: "计划ID", Value: pid, Code: true})
	}
	if rid := strings.TrimSpace(req.RunID); rid != "" && !hasLabel("运行ID") {
		fields = append(fields, notifyField{Label: "运行ID", Value: rid, Code: true})
	}
	msg := notifyMessage{
		Icon:    levelIcon(level),
		Title:   title,
		Summary: strings.TrimSpace(req.Summary),
		Fields:  fields,
		Source:  strings.TrimSpace(req.Source),
		Event:   strings.TrimSpace(req.Event),
	}
	s.notifyEventFields(r.Context(), category, msg)
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "accepted": true})
}
