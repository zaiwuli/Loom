package api

import (
	"html"
	"strings"
)

// notifyField is one labeled line in a structured notification. Code fields
// (filenames, paths, IDs, error codes) render inside <code>...</code>.
type notifyField struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Code  bool   `json:"code,omitempty"`
}

// notifyMessage is the structured notification rendered by
// formatTelegramHTML (Telegram) and plainNotifyText (webhook receivers).
type notifyMessage struct {
	Icon    string        `json:"icon,omitempty"`
	Title   string        `json:"title"`
	Summary string        `json:"summary,omitempty"`
	Fields  []notifyField `json:"fields,omitempty"`
	// Source identifies the originating component (e.g. "sorter"); Event is
	// a machine-readable event name. Passed through to webhook payloads.
	Source string `json:"source,omitempty"`
	Event  string `json:"event,omitempty"`
}

func tgEscape(s string) string {
	return html.EscapeString(s)
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

// formatTelegramHTML renders a notifyMessage as compact Telegram HTML:
// title line with icon, optional summary, then non-empty labeled fields.
// All dynamic text is HTML-escaped; values are truncated per-field and the
// whole message is kept well under Telegram's 4096-character limit by
// dropping trailing field lines rather than cutting mid-entity.
func formatTelegramHTML(m notifyMessage) string {
	var lines []string
	title := truncateRunes(strings.TrimSpace(m.Title), 120)
	head := ""
	if icon := strings.TrimSpace(m.Icon); icon != "" {
		head = tgEscape(truncateRunes(icon, 16)) + " "
	}
	lines = append(lines, head+"<b>"+tgEscape(title)+"</b>")
	if summary := strings.TrimSpace(m.Summary); summary != "" {
		lines = append(lines, tgEscape(truncateRunes(summary, 300)))
	}
	for _, f := range m.Fields {
		label := truncateRunes(strings.TrimSpace(f.Label), 30)
		value := strings.TrimSpace(f.Value)
		if label == "" || value == "" {
			continue
		}
		capRunes := 300
		if f.Code {
			capRunes = 220
		}
		v := tgEscape(truncateRunes(value, capRunes))
		if f.Code {
			v = "<code>" + v + "</code>"
		}
		lines = append(lines, tgEscape(label)+"："+v)
	}
	out := strings.Join(lines, "\n")
	for len([]rune(out)) > 3000 && len(lines) > 1 {
		lines = lines[:len(lines)-1]
		out = strings.Join(lines, "\n") + "\n…（内容过长已截断）"
	}
	return out
}

// plainNotifyText renders the same message without HTML markup for webhook
// receivers that expect plain text.
func plainNotifyText(m notifyMessage) string {
	var lines []string
	title := truncateRunes(strings.TrimSpace(m.Title), 120)
	head := ""
	if icon := strings.TrimSpace(m.Icon); icon != "" {
		head = truncateRunes(icon, 16) + " "
	}
	lines = append(lines, head+title)
	if summary := strings.TrimSpace(m.Summary); summary != "" {
		lines = append(lines, truncateRunes(summary, 300))
	}
	for _, f := range m.Fields {
		label := truncateRunes(strings.TrimSpace(f.Label), 30)
		value := strings.TrimSpace(f.Value)
		if label == "" || value == "" {
			continue
		}
		capRunes := 300
		if f.Code {
			capRunes = 220
		}
		lines = append(lines, label+"："+truncateRunes(value, capRunes))
	}
	return strings.Join(lines, "\n")
}

// levelIcon maps notification levels to the unified status icons.
func levelIcon(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "failed", "error":
		return "❌"
	case "warn", "warning":
		return "⚠️"
	case "done", "success":
		return "✅"
	default:
		return "ℹ️"
	}
}
