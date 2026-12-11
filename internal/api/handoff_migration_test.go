package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/storage"
)

func TestExtractOnlyMigrationExportsAndPurgesLegacyData(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "loom.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// Seed legacy organizing kv keys + plaintext telegram token + archived task stage.
	_ = st.SetJSON(ctx, "archiver_rules", map[string]any{"delete_before_year": 2020})
	_ = st.SetJSON(ctx, "junk_sha1_blacklist", map[string]string{"abc": "ad.txt"})
	_ = st.SetJSON(ctx, "folding_config", map[string]any{"enabled": true, "keep_days": 7})
	_ = st.SetJSON(ctx, "schedules_config", []map[string]any{{"id": "s1", "name": "nightly"}})
	_ = st.SetJSON(ctx, "git_plan_config", map[string]any{
		"repo":         "zaiwuli/loom-plans",
		"token":        "ghp_SHOULD_NOT_EXPORT",
		"token_sealed": "sealed_SHOULD_NOT_EXPORT",
	})
	_ = st.SetJSON(ctx, "workbench_last_snapshot", map[string]any{"source_cid": "1"})
	_ = st.SetJSON(ctx, "workbench_undo_runs", []any{})
	_ = st.SetJSON(ctx, "output_sha1_index", map[string]any{"entries": map[string]string{}})
	_ = st.SetJSON(ctx, "plan_path_index_12345", map[string]any{"updated_at": 1})
	_ = st.SetJSON(ctx, "ocr_config", map[string]any{"enabled": true, "endpoint": "http://loom-ocr:8080"})
	_ = st.SetJSON(ctx, "telegram_config", map[string]any{
		"enabled":        true,
		"bot_token":      "123:PLAIN_TG",
		"chat_id":        "999",
		"notify_archive": true,
	})
	_, _ = st.CreateTask(ctx, storage.Task{
		Kind:      "magnet",
		SourceURI: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		Identity:  "0123456789abcdef0123456789abcdef01234567",
		Title:     "legacy-done",
		Status:    "done",
		Stage:     "archived",
		TargetCID: "100",
	})

	srv := NewServer(config.Config{
		DataDir:         dataDir,
		DBPath:          dbPath,
		MediaRoot:       t.TempDir(),
		WorkDir:         t.TempDir(),
		Version:         "v2.0.0",
		P115HourlyLimit: 400,
		P115DailyLimit:  2800,
	}, st, events.NewBus(), fstest.MapFS{"index.html": {Data: []byte("ok")}})

	// 1. All legacy organizing keys must be purged.
	for _, k := range []string{
		"archiver_rules", "junk_sha1_blacklist", "folding_config", "schedules_config",
		"git_plan_config", "workbench_last_snapshot", "workbench_undo_runs",
		"output_sha1_index", "plan_path_index_12345", "ocr_config",
	} {
		var tmp any
		if ok, _ := st.GetJSON(ctx, k, &tmp); ok {
			t.Fatalf("expected legacy key %q purged, but still exists", k)
		}
	}

	// 2. Archived task stage must be migrated to done.
	tasks, _ := st.ListTasks(ctx, 10)
	if len(tasks) != 1 || tasks[0].Stage != "done" {
		t.Fatalf("expected task stage migrated to done, got %+v", tasks)
	}

	// 3. Telegram token sealed and notify_archive removed.
	var tgRaw map[string]any
	_, _ = st.GetJSON(ctx, "telegram_config", &tgRaw)
	if _, hasArchive := tgRaw["notify_archive"]; hasArchive {
		t.Fatalf("expected notify_archive removed: %+v", tgRaw)
	}
	if tgRaw["bot_token"] != "" || tgRaw["bot_token_sealed"] == "" {
		t.Fatalf("expected bot_token sealed in DB: %+v", tgRaw)
	}

	// 4. Legacy export file exists and contains ZERO secrets.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/maintenance/legacy-export?download=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected legacy export download 200, got %d: %s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	if strings.Contains(bodyStr, "ghp_SHOULD_NOT_EXPORT") || strings.Contains(bodyStr, "sealed_SHOULD_NOT_EXPORT") {
		t.Fatalf("legacy export leaked secret token: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, `"archiver_rules"`) || !strings.Contains(bodyStr, `"folding_config"`) {
		t.Fatalf("legacy export missing expected configs: %s", bodyStr)
	}
}

func TestRemovedRoutesReturn404AndPluginsCatalogHas9Entries(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	h := srv.Handler()

	removed := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/workbench/scan"},
		{http.MethodPost, "/api/v1/workbench/execute"},
		{http.MethodGet, "/api/v1/workbench/snapshot"},
		{http.MethodPost, "/api/v1/workbench/recompute"},
		{http.MethodGet, "/api/v1/workbench/undo-runs"},
		{http.MethodGet, "/api/v1/output-index/stats"},
		{http.MethodPost, "/api/v1/output-index/sync"},
		{http.MethodGet, "/api/v1/settings/gitplan"},
		{http.MethodPost, "/api/v1/plans/import"},
		{http.MethodGet, "/api/v1/rules"},
		{http.MethodPost, "/api/v1/rules/apply-patch"},
		{http.MethodGet, "/api/v1/settings/schedules"},
		{http.MethodGet, "/api/v1/settings/folding"},
		{http.MethodPost, "/api/v1/folding/run"},
		{http.MethodGet, "/api/v1/settings/ocr"},
		{http.MethodPost, "/api/v1/ocr/ping"},
		{http.MethodPost, "/api/v1/tasks/1/mark-organized"},
	}
	for _, tc := range removed {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for removed route %s %s, got %d", tc.method, tc.path, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("plugins status=%d", rec.Code)
	}
	var resp struct {
		Plugins []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal plugins: %v", err)
	}
	if len(resp.Plugins) != 9 {
		t.Fatalf("expected exactly 9 plugins (including sorter_link), got %d: %+v", len(resp.Plugins), resp.Plugins)
	}
	for _, p := range resp.Plugins {
		if p.Category == "archive" {
			t.Fatalf("found forbidden archive plugin in catalog: %+v", p)
		}
	}
}

func TestHandoffManifestWriteListStatusAndAuth(t *testing.T) {
	media := t.TempDir()
	work := t.TempDir()
	srv := newTestServer(t, media, work)
	ctx := context.Background()

	outDir := filepath.Join(media, "解压输出", "2026-12-09", "demo")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mid := srv.emitLocalHandoffManifest(ctx, 42, "manual", "demo.part1.rar", 2, 102400, string(extract.RouteLocal7zz), "2026-12-09", extract.Result{
		OutputPath: outDir,
		Files:      []extract.ExtractedFile{{Path: "video.mp4", Size: 50000}},
		TotalBytes: 50000,
	}, "archive")
	if len(mid) != 26 {
		t.Fatalf("expected 26-char ULID manifest_id, got %q", mid)
	}

	// List manifests
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/handoff/manifests", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list manifests status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Schema string            `json:"schema"`
		Items  []HandoffManifest `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listResp.Schema != "loom.handoff/v1" || len(listResp.Items) != 1 {
		t.Fatalf("unexpected list response: %+v", listResp)
	}
	m := listResp.Items[0]
	if m.Output.Ref != "media:/解压输出/2026-12-09/demo" {
		t.Fatalf("expected aliased local ref without host path, got %q", m.Output.Ref)
	}
	if strings.Contains(rec.Body.String(), media) {
		t.Fatalf("manifest leaked host absolute path %q", media)
	}

	// Get single manifest
	recOne := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOne, httptest.NewRequest(http.MethodGet, "/api/v1/handoff/manifests/"+mid, nil))
	if recOne.Code != http.StatusOK {
		t.Fatalf("get manifest status=%d", recOne.Code)
	}

	// Handoff status
	recSt := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recSt, httptest.NewRequest(http.MethodGet, "/api/v1/handoff/status", nil))
	if recSt.Code != http.StatusOK || !strings.Contains(recSt.Body.String(), `"circuit":"closed"`) {
		t.Fatalf("unexpected handoff status: code=%d body=%s", recSt.Code, recSt.Body.String())
	}

	// Handoff API MUST enforce Bearer auth once API tokens exist (X-SEC-06).
	sum := sha256.Sum256([]byte("handoff-token"))
	_ = srv.store.SetJSON(ctx, "api_tokens", []APITokenRecord{{ID: "ht1", Name: "sorter", Hash: hex.EncodeToString(sum[:])}})
	srv.invalidateAPITokensCache()

	recUnauth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnauth, httptest.NewRequest(http.MethodGet, "/api/v1/handoff/manifests", nil))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/v1/handoff/manifests, got %d", recUnauth.Code)
	}
	authReq := httptest.NewRequest(http.MethodGet, "/api/v1/handoff/manifests", nil)
	authReq.Header.Set("Authorization", "Bearer handoff-token")
	recAuth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAuth, authReq)
	if recAuth.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", recAuth.Code)
	}
}
