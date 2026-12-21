package api

import (
	"html"
	"strings"
	"unicode/utf8"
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

func hasLeadingEmojiOrBullet(label string) bool {
	r, size := utf8.DecodeRuneInString(label)
	if r == utf8.RuneError && size <= 1 {
		return false
	}
	switch {
	case r == '•', r == '\u2139', r == '\u203C', r == '\u2049':
		return true
	case r >= 0x2300 && r <= 0x23FF:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		return true
	case r >= 0x2B00 && r <= 0x2BFF:
		return true
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	}
	if len(label) > size {
		next, _ := utf8.DecodeRuneInString(label[size:])
		if next == '\uFE0F' || next == '\u20E3' {
			return true
		}
	}
	return false
}

// telegramFieldPrefix maps common notification field labels to lightweight
// semantic emoji prefixes in Telegram HTML rendering only.
func telegramFieldPrefix(label string) string {
	if hasLeadingEmojiOrBullet(label) {
		return ""
	}
	switch label {
	case "任务名称", "首个任务", "文件":
		return "📄"
	case "目录", "日期目录", "输出", "目标目录":
		return "📁"
	case "数量", "新增数量", "文件数", "统计":
		return "📊"
	case "详情", "摘要", "说明":
		return "📝"
	case "失败原因", "原因":
		return "💬"
	case "连接状态", "状态":
		return "✅"
	case "任务ID", "计划ID", "运行ID":
		return "🏷️"
	default:
		return "•"
	}
}

// formatTelegramHTML renders a notifyMessage as compact Telegram HTML:
// title line with icon, optional blank separator line before summary/fields,
// then non-empty labeled fields with lightweight semantic emoji prefixes.
// All dynamic text is HTML-escaped; values are truncated per-field and the
// whole message is kept well under Telegram's 4096-character limit by
// dropping trailing field lines rather than cutting mid-entity.
func formatTelegramHTML(m notifyMessage) string {
	title := truncateRunes(strings.TrimSpace(m.Title), 120)
	head := ""
	if icon := strings.TrimSpace(m.Icon); icon != "" {
		head = tgEscape(truncateRunes(icon, 16)) + " "
	}
	lines := []string{head + "<b>" + tgEscape(title) + "</b>"}

	var body []string
	if summary := strings.TrimSpace(m.Summary); summary != "" {
		body = append(body, tgEscape(truncateRunes(summary, 300)))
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
		prefix := telegramFieldPrefix(label)
		if prefix != "" {
			prefix += " "
		}
		body = append(body, prefix+tgEscape(label)+"："+v)
	}
	if len(body) > 0 {
		lines = append(lines, "")
		lines = append(lines, body...)
	}
	out := strings.Join(lines, "\n")
	for len([]rune(out)) > 3000 && len(lines) > 1 {
		lines = lines[:len(lines)-1]
		for len(lines) > 1 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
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
