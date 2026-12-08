package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/storage"
)

func newTestServer(t *testing.T, mediaRoot, workDir string) *Server {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.Config{
		ListenAddr: ":0",
		DataDir:    dataDir,
		DBPath:     filepath.Join(dataDir, "loom.db"),
		MediaRoot:  mediaRoot,
		WorkDir:    workDir,
		Version:    "test",
	}
	st, err := storage.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	bus := events.NewBus()
	distFS := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	return NewServer(cfg, st, bus, distFS)
}

func TestLocalStatusEndpoint(t *testing.T) {
	media := t.TempDir()
	missingWork := filepath.Join(t.TempDir(), "not-mounted-work")
	srv := newTestServer(t, media, missingWork)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/local/status", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Mounts []LocalMountStatus `json:"mounts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byKey := map[string]LocalMountStatus{}
	for _, m := range resp.Mounts {
		byKey[m.Key] = m
	}
	if !byKey["media"].Exists || !byKey["media"].Readable || !byKey["media"].Writable {
		t.Fatalf("expected media mount healthy, got %+v", byKey["media"])
	}
	if byKey["media"].TotalBytes == 0 {
		t.Fatalf("expected non-zero TotalBytes for media mount")
	}
	if byKey["work"].Exists {
		t.Fatalf("expected missing work mount Exists=false, got %+v", byKey["work"])
	}
}

func TestLocalFoldersSecurityAndBrowsing(t *testing.T) {
	base := t.TempDir()
	media := filepath.Join(base, "media")
	outside := filepath.Join(base, "secret_outside")
	work := filepath.Join(base, "work")
	for _, d := range []string{
		filepath.Join(media, "Movies", "2026"),
		filepath.Join(media, "Downloads"),
		filepath.Join(media, ".hidden_dir"),
		outside,
		filepath.Join(outside, "non_existent_secret_dir"),
		work,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	// Symlink escaping outside media root
	escapeLink := filepath.Join(media, "escape_link")
	if err := os.Symlink(outside, escapeLink); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink privilege unavailable on Windows: %v", err)
		}
		t.Fatalf("symlink escape: %v", err)
	}
	// Symlink staying inside media root
	innerLink := filepath.Join(media, "inner_link")
	if err := os.Symlink(filepath.Join(media, "Movies"), innerLink); err != nil {
		t.Fatalf("symlink inner: %v", err)
	}

	srv := newTestServer(t, media, work)

	// 1. Default root listing drops hidden and escaping symlink, keeps normal dirs & inner symlink
	req := httptest.NewRequest(http.MethodGet, "/api/v1/local/folders?path="+media, nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Path        string            `json:"path"`
		ParentPath  string            `json:"parent_path"`
		Breadcrumbs []LocalBreadcrumb `json:"breadcrumbs"`
		Folders     []LocalFolderItem `json:"folders"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	names := map[string]bool{}
	for _, f := range listResp.Folders {
		names[f.Name] = true
	}
	if !names["Downloads"] || !names["Movies"] || !names["inner_link"] {
		t.Fatalf("missing expected folders: %+v", listResp.Folders)
	}
	if names[".hidden_dir"] || names["escape_link"] {
		t.Fatalf("unexpected hidden or escaping folder exposed: %+v", listResp.Folders)
	}

	// 2. Direct path traversal attempt must be rejected (403)
	for _, bad := range []string{
		"/",
		outside,
		filepath.Join(media, "..", "secret_outside"),
		escapeLink,
		"relative/path",
	} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/local/folders?path="+bad, nil)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for bad path %q, got %d (%s)", bad, w.Code, w.Body.String())
		}
	}

	// 3. Nested subfolder returns accurate breadcrumbs and parent_path
	sub := filepath.Join(media, "Movies", "2026")
	rSub := httptest.NewRequest(http.MethodGet, "/api/v1/local/folders?path="+sub, nil)
	wSub := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wSub, rSub)
	if wSub.Code != http.StatusOK {
		t.Fatalf("expected 200 for subfolder, got %d: %s", wSub.Code, wSub.Body.String())
	}
	var subResp struct {
		ParentPath  string            `json:"parent_path"`
		Breadcrumbs []LocalBreadcrumb `json:"breadcrumbs"`
	}
	_ = json.Unmarshal(wSub.Body.Bytes(), &subResp)
	if subResp.ParentPath != filepath.Join(media, "Movies") {
		t.Fatalf("expected parent %s, got %s", filepath.Join(media, "Movies"), subResp.ParentPath)
	}
	if len(subResp.Breadcrumbs) != 3 {
		t.Fatalf("expected 3 breadcrumbs, got %+v", subResp.Breadcrumbs)
	}
}

func TestPathsCenterUnifiedSavePreservesSecretsAndRules(t *testing.T) {
	media := t.TempDir()
	work := t.TempDir()
	srv := newTestServer(t, media, work)
	ctx := context.Background()

	// Seed existing 115 cookie & unpack passwords to verify backward-compatible preservation
	sealedCookie, err := srv.store.SealString("UID=123; CID=456; SEID=789")
	if err != nil {
		t.Fatalf("seal cookie: %v", err)
	}
	if err := srv.store.SetJSON(ctx, "p115_config", P115Config{
		CookieSealed: sealedCookie,
		HasCookie:    true,
		CloudRootCID: "100",
		ScanDepth:    4,
	}); err != nil {
		t.Fatalf("seed p115: %v", err)
	}
	srv.reloadP115(ctx)

	if err := srv.saveUnpackConfig(ctx, UnpackConfig{
		ExtractOutputCID: "200",
		OriginalAction:   "keep",
		Passwords:        []string{"secret123", "pass456"},
	}); err != nil {
		t.Fatalf("seed unpack: %v", err)
	}

	// PUT invalid local_dir source should fail atomically without modifying p115_config
	badPayload := map[string]any{
		"p115":   map[string]any{"cloud_root_cid": "999", "offline_cid": "888"},
		"unpack": map[string]any{"extract_output_cid": "777"},
		"archive": map[string]any{
			"default_output_root_cid": "666",
		},
		"local": map[string]any{
			"media_root":        media,
			"work_dir":          work,
			"min_free_space_gb": 10,
		},
		"sources": []map[string]any{
			{"kind": "local_dir", "name": "BadRoot", "target": "/", "enabled": true},
		},
	}
	badBody, _ := json.Marshal(badPayload)
	recBad := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBad, httptest.NewRequest(http.MethodPut, "/api/v1/settings/paths", bytes.NewReader(badBody)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for root / source, got %d", recBad.Code)
	}
	if srv.p115.CloudRootCID != "100" {
		t.Fatalf("expected atomic reject to preserve CloudRootCID=100, got %s", srv.p115.CloudRootCID)
	}

	// PUT valid unified config
	goodPayload := map[string]any{
		"p115": map[string]any{
			"cloud_root_cid": "101",
			"offline_cid":    "102",
			"offline_name":   "离线下载",
		},
		"unpack": map[string]any{
			"extract_output_cid": "103",
		},
		"archive": map[string]any{
			"default_output_root_cid": "104",
		},
		"local": map[string]any{
			"media_root":        media,
			"work_dir":          work,
			"extract_output":    filepath.Join(media, "out"),
			"min_free_space_gb": 8,
		},
		"sources": []map[string]any{
			{"kind": "cloud_115", "name": "115监控", "target": "102", "enabled": true},
			{"kind": "local_dir", "name": "NAS本地", "target": filepath.Join(media, "Downloads"), "enabled": true},
		},
	}
	goodBody, _ := json.Marshal(goodPayload)
	recGood := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGood, httptest.NewRequest(http.MethodPut, "/api/v1/settings/paths", bytes.NewReader(goodBody)))
	if recGood.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recGood.Code, recGood.Body.String())
	}

	// Verify secrets & policies were preserved!
	if !srv.p115.HasCookie || srv.p115.ScanDepth != 4 {
		t.Fatalf("expected p115 cookie & scan_depth preserved, got %+v", srv.p115)
	}
	unpackAfter := srv.loadUnpackConfig(ctx)
	if unpackAfter.ExtractOutputCID != "103" || unpackAfter.OriginalAction != "keep" || len(unpackAfter.Passwords) != 2 {
		t.Fatalf("expected unpack passwords & original_action preserved, got %+v", unpackAfter)
	}
	rulesAfter, _ := srv.store.LoadRules(ctx)
	if rulesAfter.DefaultOutputRootCID != "104" {
		t.Fatalf("expected archive default_output_root_cid=104, got %s", rulesAfter.DefaultOutputRootCID)
	}
}

func TestInitLocalDirsAndLocalOriginalAction(t *testing.T) {
	mediaDir := t.TempDir()
	srv := newTestServer(t, mediaDir, filepath.Join(t.TempDir(), "missing-work"))

	// 1. One-click init local dirs under /media (no separate /work mount needed)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/local/init-dirs", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("init-dirs failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, sub := range []string{"待解压", "解压输出", "原包留存", ".loom-work"} {
		if st, err := os.Stat(filepath.Join(mediaDir, sub)); err != nil || !st.IsDir() {
			t.Fatalf("expected dir %s to be created: err=%v", sub, err)
		}
	}

	// Verify /api/v1/local/status reflects .loom-work fallback instead of resetting to missing /work
	statusRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(statusRec, httptest.NewRequest(http.MethodGet, "/api/v1/local/status", nil))
	var statusResp struct {
		Mounts      []LocalMountStatus `json:"mounts"`
		LocalConfig LocalPathsConfig   `json:"local_config"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	for _, m := range statusResp.Mounts {
		if m.Key == "work" && (!m.Exists || !m.Writable || m.Path != filepath.Join(mediaDir, ".loom-work")) {
			t.Fatalf("expected work mount to persist as %s, got %+v", filepath.Join(mediaDir, ".loom-work"), m)
		}
	}

	// 2. Test OriginalAction = archive moves archive to 原包留存/YYYY-MM-DD/
	sample1 := filepath.Join(mediaDir, "待解压", "pack1.zip")
	if err := os.WriteFile(sample1, []byte("zip1"), 0o644); err != nil {
		t.Fatal(err)
	}
	note1 := srv.applyLocalOriginalAction(t.Context(), UnpackConfig{OriginalAction: "archive"}, []string{sample1})
	if !strings.Contains(note1, "原包留存") {
		t.Fatalf("expected archive note, got %q", note1)
	}
	if _, err := os.Stat(sample1); !os.IsNotExist(err) {
		t.Fatalf("expected sample1 moved out of inbox")
	}

	// 3. Test OriginalAction = delete removes archive cleanly
	sample2 := filepath.Join(mediaDir, "待解压", "pack2.zip")
	if err := os.WriteFile(sample2, []byte("zip2"), 0o644); err != nil {
		t.Fatal(err)
	}
	note2 := srv.applyLocalOriginalAction(t.Context(), UnpackConfig{OriginalAction: "delete"}, []string{sample2})
	if !strings.Contains(note2, "已删除本地原包") {
		t.Fatalf("expected delete note, got %q", note2)
	}
	if _, err := os.Stat(sample2); !os.IsNotExist(err) {
		t.Fatalf("expected sample2 deleted")
	}
}
