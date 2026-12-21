package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

func TestMatchBarkPathStripAndFilter(t *testing.T) {
	rel, ok, stripped := matchBarkPath("/115open/最近接收/AVDB/综合讨论区/2026-12-08", "/115open", "")
	if !ok || !stripped || rel != "最近接收/AVDB/综合讨论区/2026-12-08" {
		t.Fatalf("unexpected result: rel=%q ok=%v stripped=%v", rel, ok, stripped)
	}

	rel, ok, stripped = matchBarkPath("/115open/最近接收/AVDB/综合讨论区/2026-12-08", "/115open", "/最近接收/AVDB")
	if !ok || !stripped || rel != "最近接收/AVDB/综合讨论区/2026-12-08" {
		t.Fatalf("expected match after strip: rel=%q ok=%v stripped=%v", rel, ok, stripped)
	}

	rel, ok, _ = matchBarkPath("/115open/其他目录/test.zip", "/115open", "/最近接收/AVDB")
	if ok || rel != "" {
		t.Fatalf("expected mismatch, got rel=%q ok=%v", rel, ok)
	}

	rel, ok, stripped = matchBarkPath("/115open", "/115open", "")
	if ok || !stripped || rel != "" {
		t.Fatalf("expected bare mount root to be ignored: rel=%q ok=%v stripped=%v", rel, ok, stripped)
	}

	if rel, ok, _ := matchBarkPath("/115open/../etc/passwd", "/115open", ""); ok || rel != "" {
		t.Fatalf("expected traversal rejected, got rel=%q ok=%v", rel, ok)
	}
}

func TestMatchUniqueDir(t *testing.T) {
	files := []p115.CloudFile{
		{FID: "1", Name: "最近接收", IsDir: true},
		{FID: "2", Name: "AVDB", IsDir: true},
		{FID: "3", Name: "dup", IsDir: true},
		{FID: "4", Name: "DUP", IsDir: true},
		{FID: "5", Name: "notadir.zip", IsDir: false},
	}
	if d, cnt := matchUniqueDir(files, "最近接收"); cnt != 1 || d.FID != "1" {
		t.Fatalf("expected exact dir match, got %+v cnt=%d", d, cnt)
	}
	if d, cnt := matchUniqueDir(files, "avdb"); cnt != 1 || d.FID != "2" {
		t.Fatalf("expected fold dir match, got %+v cnt=%d", d, cnt)
	}
	if _, cnt := matchUniqueDir(files, "Dup"); cnt != 2 {
		t.Fatalf("expected duplicate count=2, got %d", cnt)
	}
	if _, cnt := matchUniqueDir(files, "115open"); cnt != 0 {
		t.Fatalf("expected missing dir count=0, got %d", cnt)
	}
}

func TestBarkTriggerConfigStripPrefixPersistence(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st}

	body, _ := json.Marshal(BarkTriggerConfig{
		Enabled:     true,
		DeviceKey:   "loom_test_key",
		WindowSec:   90,
		StripPrefix: "115open/",
		BarkPrefix:  "/最近接收/AVDB/",
		AutoExtract: true,
	})
	rec := httptest.NewRecorder()
	srv.handlePutBarkTrigger(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/bark-trigger", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", rec.Code, rec.Body.String())
	}

	got := srv.loadBarkTriggerConfig(context.Background())
	if got.StripPrefix != "/115open" || got.BarkPrefix != "/最近接收/AVDB" {
		t.Fatalf("unexpected normalized prefixes: strip=%q bark=%q", got.StripPrefix, got.BarkPrefix)
	}
}

func TestHandleTelegramBotCommand(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st, gov: p115.NewGovernorWithLimits(400, 2800), startedAt: time.Now().Add(-5 * time.Minute)}
	st.AppendLog(context.Background(), "system", "info", "test log entry")
	st.AppendLog(context.Background(), "bark", "warn", "bark warn sample")

	if reply := srv.handleTelegramBotCommand(context.Background(), "plain hello"); reply != "" {
		t.Fatalf("expected non-command ignored, got %q", reply)
	}
	if menu := srv.handleTelegramBotReply(context.Background(), "/menu"); menu.ReplyMarkup == nil || !menu.HTML || !strings.Contains(menu.Text, "🎛 <b>云锦解压快捷控制面板</b>") {
		t.Fatalf("expected /menu with HTML panel and inline keyboard, got %+v", menu)
	}
	if start := srv.handleTelegramBotReply(context.Background(), "/start"); start.ReplyMarkup == nil || !start.HTML || !strings.Contains(start.Text, "<code>magnet</code>") {
		t.Fatalf("expected /start with HTML panel and inline keyboard, got %+v", start)
	}
	if reply := srv.handleTelegramBotCommand(context.Background(), "/status@mybot"); !strings.Contains(reply, "云锦运行状态") || !strings.Contains(reply, "风控") {
		t.Fatalf("unexpected /status reply: %q", reply)
	}
	if reply := srv.handleTelegramBotCommand(context.Background(), "/bark"); !strings.Contains(reply, "Bark 联动状态") {
		t.Fatalf("unexpected /bark reply: %q", reply)
	}
	if reply := srv.handleTelegramBotCommand(context.Background(), "/logs bark"); !strings.Contains(reply, "bark warn sample") || strings.Contains(reply, "test log entry") {
		t.Fatalf("unexpected filtered /logs bark reply: %q", reply)
	}
	if reply := srv.handleTelegramBotCommand(context.Background(), "/cancel abc"); !strings.Contains(reply, "用法") {
		t.Fatalf("unexpected /cancel usage reply: %q", reply)
	}
	if reply := srv.handleTelegramBotCommand(context.Background(), "/help"); strings.Contains(reply, "/fold") || !strings.Contains(reply, "/scan") {
		t.Fatalf("unexpected /help reply: %q", reply)
	}
	cmds := telegramBotCommands()
	if len(cmds) != 11 {
		t.Fatalf("expected 11 extract/offline bot commands, got %d", len(cmds))
	}
	wantPrefixes := map[string]string{
		"menu":       "🎛 ",
		"status":     "📊 ",
		"tasks":      "📋 ",
		"add":        "📥 ",
		"retry":      "🔄 ",
		"cancel":     "🚫 ",
		"scan":       "📦 ",
		"bark":       "🔔 ",
		"logs":       "📜 ",
		"clearcache": "🧹 ",
		"help":       "❓ ",
	}
	for _, c := range cmds {
		if c["command"] == "fold" || c["command"] == "organize" {
			t.Fatalf("unexpected removed command in menu: %+v", c)
		}
		wantPrefix, ok := wantPrefixes[c["command"]]
		if !ok {
			t.Fatalf("unexpected command in menu: %+v", c)
		}
		if !strings.HasPrefix(c["description"], wantPrefix) {
			t.Fatalf("command %q description %q missing prefix %q", c["command"], c["description"], wantPrefix)
		}
	}

	// Verify quick menu inline keyboard layout and icon alignment with bot commands.
	markup := telegramQuickMenuMarkup()
	rows, ok := markup["inline_keyboard"].([][]map[string]string)
	if !ok || len(rows) != 4 {
		t.Fatalf("expected 4 inline_keyboard rows, got %#v", markup["inline_keyboard"])
	}
	for i, row := range rows {
		if len(row) != 2 {
			t.Fatalf("row %d expected 2 buttons, got %d", i, len(row))
		}
		for _, btn := range row {
			cmd := strings.TrimPrefix(btn["callback_data"], "cmd:/")
			if wantPrefix, ok := wantPrefixes[cmd]; !ok || !strings.HasPrefix(btn["text"], wantPrefix) {
				t.Fatalf("button %+v does not match command prefix %q", btn, wantPrefix)
			}
		}
	}

	// Verify sendTelegramReply preserves preformatted HTML for /menu while still escaping plain replies.
	var sent []map[string]any
	mockTG := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer mockTG.Close()

	tgCfg := TelegramConfig{APIBase: mockTG.URL}
	srv.sendTelegramReply(context.Background(), tgCfg, "tok", "1001", srv.handleTelegramBotReply(context.Background(), "/menu"))
	srv.sendTelegramReply(context.Background(), tgCfg, "tok", "1001", tgBotReply{Text: "用法：/add <链接> & 测试"})
	if len(sent) != 2 {
		t.Fatalf("expected 2 sent replies, got %d", len(sent))
	}
	if sent[0]["parse_mode"] != "HTML" || !strings.Contains(sent[0]["text"].(string), "<b>云锦解压快捷控制面板</b>") || sent[0]["reply_markup"] == nil {
		t.Fatalf("unexpected /menu sent payload: %+v", sent[0])
	}
	if sent[1]["parse_mode"] != "HTML" || sent[1]["text"] != "用法：/add &lt;链接&gt; &amp; 测试" {
		t.Fatalf("plain reply must remain HTML-escaped, got: %+v", sent[1])
	}
}
