package api

import (
	"strings"
	"testing"
)

func TestFormatTelegramHTMLEscapesAndTruncates(t *testing.T) {
	out := formatTelegramHTML(notifyMessage{
		Icon:  "✅",
		Title: "整理<完成>&收尾",
		Fields: []notifyField{
			{Label: "任务名称", Value: "a<b>&c.zip", Code: true},
			{Label: "目录", Value: "/media/合集（2024），上集/<x>", Code: true},
			{Label: "空字段", Value: "  "},
		},
	})
	for _, want := range []string{
		"✅ <b>整理&lt;完成&gt;&amp;收尾</b>\n\n",
		"📄 任务名称：<code>a&lt;b&gt;&amp;c.zip</code>",
		"📁 目录：<code>/media/合集（2024），上集/&lt;x&gt;</code>",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "空字段") {
		t.Fatalf("empty fields must be skipped:\n%s", out)
	}
	if strings.Contains(out, "<b>整理<完成>") {
		t.Fatalf("unescaped title leaked:\n%s", out)
	}
}

func TestFormatTelegramHTMLTruncatesLongValues(t *testing.T) {
	long := strings.Repeat("长", 5000)
	manyFields := make([]notifyField, 0, 20)
	manyFields = append(manyFields, notifyField{Label: "错误", Value: long, Code: true})
	for i := 0; i < 16; i++ {
		manyFields = append(manyFields, notifyField{Label: "文件", Value: strings.Repeat("f", 1000), Code: true})
	}
	out := formatTelegramHTML(notifyMessage{
		Title:  "失败",
		Fields: manyFields,
	})
	if len([]rune(out)) > 3200 {
		t.Fatalf("formatted message too long: %d runes", len([]rune(out)))
	}
	if !strings.Contains(out, "…（内容过长已截断）") {
		t.Fatalf("expected total truncation marker:\n%s", out)
	}
	if strings.Contains(out, "<code>") && strings.Count(out, "<code>") != strings.Count(out, "</code>") {
		t.Fatalf("unbalanced <code> tags after truncation:\n%s", out)
	}
}

func TestFormatTelegramHTMLSuccessExample(t *testing.T) {
	out := formatTelegramHTML(notifyMessage{
		Icon: "✅", Title: "整理完成",
		Fields: []notifyField{
			{Label: "任务名称", Value: "示例合集.zip", Code: true},
			{Label: "统计", Value: "完成 12 · 跳过 1 · 失败 0"},
		},
	})
	want := "✅ <b>整理完成</b>\n\n📄 任务名称：<code>示例合集.zip</code>\n📊 统计：完成 12 · 跳过 1 · 失败 0"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestFormatTelegramHTMLTitleOnlyNoExtraBlankLine(t *testing.T) {
	out := formatTelegramHTML(notifyMessage{
		Icon:  "ℹ️",
		Title: "仅标题通知",
		Fields: []notifyField{
			{Label: "空值", Value: "   "},
		},
	})
	want := "ℹ️ <b>仅标题通知</b>"
	if out != want {
		t.Fatalf("title-only message must not have blank lines: got %q want %q", out, want)
	}
}

func TestFormatTelegramHTMLFieldPrefixMappingAndNoDuplicateEmoji(t *testing.T) {
	cases := []struct {
		label string
		want  string
	}{
		{"任务名称", "📄 任务名称：v"},
		{"首个任务", "📄 首个任务：v"},
		{"文件", "📄 文件：v"},
		{"目录", "📁 目录：v"},
		{"日期目录", "📁 日期目录：v"},
		{"输出", "📁 输出：v"},
		{"目标目录", "📁 目标目录：v"},
		{"数量", "📊 数量：v"},
		{"新增数量", "📊 新增数量：v"},
		{"文件数", "📊 文件数：v"},
		{"统计", "📊 统计：v"},
		{"详情", "📝 详情：v"},
		{"摘要", "📝 摘要：v"},
		{"说明", "📝 说明：v"},
		{"失败原因", "💬 失败原因：v"},
		{"原因", "💬 原因：v"},
		{"连接状态", "✅ 连接状态：v"},
		{"状态", "✅ 状态：v"},
		{"任务ID", "🏷️ 任务ID：v"},
		{"计划ID", "🏷️ 计划ID：v"},
		{"运行ID", "🏷️ 运行ID：v"},
		{"自定义标签", "• 自定义标签：v"},
		{"📌 已带图标", "📌 已带图标：v"},
		{"✅ 状态", "✅ 状态：v"},
		{"• 已带圆点", "• 已带圆点：v"},
	}
	for _, tc := range cases {
		out := formatTelegramHTML(notifyMessage{
			Icon:   "🔔",
			Title:  "标题",
			Fields: []notifyField{{Label: tc.label, Value: "v"}},
		})
		want := "🔔 <b>标题</b>\n\n" + tc.want
		if out != want {
			t.Fatalf("label %q: got %q, want %q", tc.label, out, want)
		}
	}
}

func TestPlainNotifyTextHasNoHTML(t *testing.T) {
	out := plainNotifyText(notifyMessage{
		Icon: "❌", Title: "任务失败",
		Fields: []notifyField{
			{Label: "任务名称", Value: "a<x>&y.zip", Code: true},
			{Label: "日期目录", Value: "2026-12-16", Code: true},
		},
	})
	if strings.Contains(out, "<b>") || strings.Contains(out, "<code>") {
		t.Fatalf("plain text must not contain HTML markup tags:\n%s", out)
	}
	if strings.Contains(out, "📄") || strings.Contains(out, "📁") {
		t.Fatalf("plain text must not inject Telegram field emoji prefixes:\n%s", out)
	}
	if !strings.Contains(out, "任务名称：a<x>&y.zip") || !strings.Contains(out, "日期目录：2026-12-16") {
		t.Fatalf("unexpected plain text:\n%s", out)
	}
}
