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

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

func TestMatchBarkPathStripAndFilter(t *testing.T) {
	// Virtual mount prefix "/115open" is stripped cleanly.
	rel, ok, stripped := matchBarkPath("/115open/最近接收/AVDB/综合讨论区/2026-12-08", "/115open", "")
	if !ok || !stripped || rel != "最近接收/AVDB/综合讨论区/2026-12-08" {
		t.Fatalf("unexpected result: rel=%q ok=%v stripped=%v", rel, ok, stripped)
	}

	// Both strip prefix and listen filter prefix work together.
	rel, ok, stripped = matchBarkPath("/115open/最近接收/AVDB/综合讨论区/2026-12-08", "/115open", "/最近接收/AVDB")
	if !ok || !stripped || rel != "最近接收/AVDB/综合讨论区/2026-12-08" {
		t.Fatalf("expected match after strip: rel=%q ok=%v stripped=%v", rel, ok, stripped)
	}

	// Path outside listen filter prefix is rejected.
	rel, ok, _ = matchBarkPath("/115open/其他目录/test.zip", "/115open", "/最近接收/AVDB")
	if ok || rel != "" {
		t.Fatalf("expected mismatch, got rel=%q ok=%v", rel, ok)
	}

	// Exact strip prefix with no subpath does not trigger root sweep.
	rel, ok, stripped = matchBarkPath("/115open", "/115open", "")
	if ok || !stripped || rel != "" {
		t.Fatalf("expected bare mount root to be ignored: rel=%q ok=%v stripped=%v", rel, ok, stripped)
	}

	// Traversal segments are rejected.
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

func TestFilterSafeScheduleItems(t *testing.T) {
	items := []WorkbenchPlanItem{
		{FID: "1", OriginalName: "ok1.mp4", ProposedName: "ok1.mp4", TargetSubdir: "酒店偷拍/2026-12", ActionType: "move", BundleKind: archive.BundleSingleVideo},
		{FID: "2", OriginalName: "trash.txt", ProposedName: "trash.txt", TargetSubdir: "待清理", ActionType: "trash", BundleKind: archive.BundleMixed},
		{FID: "3", OriginalName: "review.mp4", ProposedName: "review.mp4", TargetSubdir: "过渡待定", ActionType: "move", ReviewRequired: true},
		{FID: "4", OriginalName: "locked.mp4", ProposedName: "locked.mp4", TargetSubdir: "酒店偷拍/2026-12", ActionType: "move", Locked: true},
		{FID: "5", OriginalName: "pkg.zip", ProposedName: "pkg.zip", TargetSubdir: "压缩包", ActionType: "move", BundleKind: archive.BundleArchive},
		{FID: "6", OriginalName: "dup.mp4", ProposedName: "ok1.mp4", TargetSubdir: "酒店偷拍/2026-12", ActionType: "move"},
		{FID: "7", OriginalName: "ok2.mp4", ProposedName: "ok2.mp4", TargetSubdir: "酒店偷拍/2026-12", ActionType: "move"},
	}

	safe := filterSafeScheduleItems(items, 50)
	if len(safe) != 2 || safe[0].FID != "1" || safe[1].FID != "7" || !safe[0].Selected || !safe[1].Selected {
		t.Fatalf("unexpected safe schedule items: %+v", safe)
	}

	capped := filterSafeScheduleItems(items, 1)
	if len(capped) != 1 || capped[0].FID != "1" {
		t.Fatalf("expected cap=1, got %+v", capped)
	}
}

func TestHandleTelegramBotCommand(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st, startedAt: time.Now().Add(-5 * time.Minute)}
	st.AppendLog(context.Background(), "system", "info", "test log entry")
	st.AppendLog(context.Background(), "bark", "warn", "bark warn sample")

	if reply := srv.handleTelegramBotCommand(context.Background(), "plain hello"); reply != "" {
		t.Fatalf("expected non-command ignored, got %q", reply)
	}
	if menu := srv.handleTelegramBotReply(context.Background(), "/menu"); menu.ReplyMarkup == nil || !strings.Contains(menu.Text, "快捷控制面板") {
		t.Fatalf("expected /menu with inline keyboard, got %+v", menu)
	}
	if reply := srv.handleTelegramBotCommand(context.Background(), "/status@mybot"); !strings.Contains(reply, "织机运行状态") || !strings.Contains(reply, "日期折叠") {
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
	if reply := srv.handleTelegramBotCommand(context.Background(), "/help"); !strings.Contains(reply, "/organize") || !strings.Contains(reply, "/fold") {
		t.Fatalf("unexpected /help reply: %q", reply)
	}
	if cmds := telegramBotCommands(); len(cmds) < 10 {
		t.Fatalf("expected rich bot menu commands, got %d", len(cmds))
	}
}
