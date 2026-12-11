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
		"✅ <b>整理&lt;完成&gt;&amp;收尾</b>",
		"任务名称：<code>a&lt;b&gt;&amp;c.zip</code>",
		"目录：<code>/media/合集（2024），上集/&lt;x&gt;</code>",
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
	out := formatTelegramHTML(notifyMessage{
		Title: "失败",
		Fields: []notifyField{
			{Label: "错误", Value: long, Code: true},
			{Label: "文件", Value: strings.Repeat("f", 1000), Code: true},
		},
	})
	if len([]rune(out)) > 3200 {
		t.Fatalf("formatted message too long: %d runes", len([]rune(out)))
	}
	if !strings.Contains(out, "…") {
		t.Fatalf("expected truncation marker:\n%s", out)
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
	want := "✅ <b>整理完成</b>\n任务名称：<code>示例合集.zip</code>\n统计：完成 12 · 跳过 1 · 失败 0"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestPlainNotifyTextHasNoHTML(t *testing.T) {
	out := plainNotifyText(notifyMessage{
		Icon: "❌", Title: "任务失败",
		Fields: []notifyField{{Label: "任务名称", Value: "a<x>&y.zip", Code: true}},
	})
	if strings.Contains(out, "<b>") || strings.Contains(out, "<code>") {
		t.Fatalf("plain text must not contain HTML markup tags:\n%s", out)
	}
	if !strings.Contains(out, "任务名称：a<x>&y.zip") {
		t.Fatalf("unexpected plain text:\n%s", out)
	}
}
