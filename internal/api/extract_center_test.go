package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func createTestZip(t *testing.T, dst string, files map[string]string) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip entry %s: %v", name, err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
}

func TestExtractScanLocalAndSplitVolumes(t *testing.T) {
	media := t.TempDir()
	work := t.TempDir()
	sub := filepath.Join(media, "Downloads")
	_ = os.MkdirAll(sub, 0o755)

	// 1. Single valid zip
	createTestZip(t, filepath.Join(sub, "movie.zip"), map[string]string{"movie.mp4": "fake-video"})
	// 2. Complete split RAR (part1 + part2) -> should group into 1 item with volume_count=2
	_ = os.WriteFile(filepath.Join(sub, "pack.part1.rar"), []byte("p1"), 0o644)
	_ = os.WriteFile(filepath.Join(sub, "pack.part2.rar"), []byte("p2"), 0o644)
	// 3. Incomplete split 7z (.001 + .003 missing .002) -> route skip_missing_volume
	_ = os.WriteFile(filepath.Join(sub, "broken.7z.001"), []byte("b1"), 0o644)
	_ = os.WriteFile(filepath.Join(sub, "broken.7z.003"), []byte("b3"), 0o644)

	srv := newTestServer(t, media, work)
	body, _ := json.Marshal(map[string]any{"mode": "local", "target": sub})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/extract/scan", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Items []ExtractScanItem `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Items) != 3 {
		t.Fatalf("expected 3 primary archive groups, got %d: %+v", len(resp.Items), resp.Items)
	}
	byName := map[string]ExtractScanItem{}
	for _, it := range resp.Items {
		byName[it.Name] = it
	}
	if byName["pack.part1.rar"].VolumeCount != 2 || byName["pack.part1.rar"].Route != "local_7zz" {
		t.Fatalf("unexpected pack.part1.rar: %+v", byName["pack.part1.rar"])
	}
	if byName["broken.7z.001"].Route != "skip_missing_volume" {
		t.Fatalf("expected skip_missing_volume for broken.7z.001, got %+v", byName["broken.7z.001"])
	}
	if !byName["movie.zip"].CanPeekZip {
		t.Fatalf("expected movie.zip CanPeekZip=true")
	}
}

func TestExtractPeekLocalZipAndBoundary(t *testing.T) {
	media := t.TempDir()
	outside := t.TempDir()
	work := t.TempDir()

	zipPath := filepath.Join(media, "demo.zip")
	createTestZip(t, zipPath, map[string]string{
		"folder/video.mp4": "1234567890",
		"folder/cover.jpg": "img",
	})
	outsideZip := filepath.Join(outside, "secret.zip")
	createTestZip(t, outsideZip, map[string]string{"a.txt": "secret"})

	srv := newTestServer(t, media, work)

	// Valid local ZIP peek
	body, _ := json.Marshal(map[string]any{"mode": "local", "local_path": zipPath})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/extract/peek", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK           bool `json:"ok"`
		TotalEntries int  `json:"total_entries"`
		HasEncrypted bool `json:"has_encrypted"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || resp.TotalEntries != 2 || resp.HasEncrypted {
		t.Fatalf("unexpected peek resp: %+v", resp)
	}

	// Outside mount root must be blocked (403)
	badBody, _ := json.Marshal(map[string]any{"mode": "local", "local_path": outsideZip})
	recBad := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v1/extract/peek", bytes.NewReader(badBody)))
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outside zip, got %d", recBad.Code)
	}
}

func TestLocalMonitorStabilityTracker(t *testing.T) {
	tr := newLocalMonitorTracker()
	now := time.Now()
	oldMT := now.Add(-2 * time.Minute)
	freshMT := now.Add(-5 * time.Second)

	// Zero-size file never triggers
	if tr.observe("/media/a.zip", 1, 0, oldMT, now, 45*time.Second) {
		t.Fatal("zero-size file should not trigger")
	}
	// First observation never triggers
	if tr.observe("/media/a.zip", 1, 1024, oldMT, now, 45*time.Second) {
		t.Fatal("first observation should not trigger")
	}
	// Changing size resets stability counter
	if tr.observe("/media/a.zip", 1, 2048, oldMT, now, 45*time.Second) {
		t.Fatal("growing file should reset stability counter")
	}
	// Same size + old mtime on 2nd consecutive poll triggers once
	if !tr.observe("/media/a.zip", 1, 2048, oldMT, now, 45*time.Second) {
		t.Fatal("expected stable file to trigger on 2nd consecutive poll")
	}
	// Already triggered file does not re-trigger
	if tr.observe("/media/a.zip", 1, 2048, oldMT, now, 45*time.Second) {
		t.Fatal("already triggered file should not trigger again")
	}
	// Too-fresh mtime (< minAge) does not trigger even on 2nd poll
	_ = tr.observe("/media/b.zip", 1, 4096, freshMT, now, 45*time.Second)
	if tr.observe("/media/b.zip", 1, 4096, freshMT, now, 45*time.Second) {
		t.Fatal("file newer than minAge should wait")
	}
}

func TestSafeArchiveFolderName(t *testing.T) {
	cases := map[string]string{
		"/media/movie.part1.rar": "movie",
		"/media/pack.7z.001":     "pack",
		"/media/data.tar.gz":     "data",
		"/media/demo.zip":        "demo",
		".zip":                   "extracted",
		"..":                     "extracted",
		".":                      "extracted",
	}
	for in, want := range cases {
		if got := safeArchiveFolderName(in); got != want {
			t.Fatalf("safeArchiveFolderName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHardSandboxBlocksSystemPathsAndSourcesBypass(t *testing.T) {
	media := t.TempDir()
	work := t.TempDir()
	srv := newTestServer(t, media, work)

	// 1. PUT /api/v1/settings/paths trying to point media_root to /etc must be rejected (400)
	badPaths, _ := json.Marshal(map[string]any{
		"local": map[string]any{"media_root": "/etc", "work_dir": work, "min_free_space_gb": 5},
	})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/paths", bytes.NewReader(badPaths)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when pointing media_root to /etc, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. PUT /api/v1/settings/sources trying to bypass sandbox with /etc must be rejected (400)
	badSrc, _ := json.Marshal(map[string]any{
		"items": []map[string]any{{"kind": "local_dir", "name": "etc", "target": "/etc", "enabled": true}},
	})
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodPut, "/api/v1/settings/sources", bytes.NewReader(badSrc)))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when putting /etc to /api/v1/settings/sources, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

func TestLegacyPlaintextCookiePreservedOnPathsSave(t *testing.T) {
	media := t.TempDir()
	work := t.TempDir()
	srv := newTestServer(t, media, work)
	ctx := t.Context()

	// Simulate legacy plaintext p115_config
	if err := srv.store.SetJSON(ctx, "p115_config", P115Config{
		Cookie:       "UID=legacy_1; CID=2; SEID=3",
		CloudRootCID: "10",
	}); err != nil {
		t.Fatal(err)
	}
	srv.reloadP115(ctx)

	payload, _ := json.Marshal(map[string]any{
		"p115":  map[string]any{"cloud_root_cid": "20"},
		"local": map[string]any{"media_root": media, "work_dir": work, "min_free_space_gb": 5},
	})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/paths", bytes.NewReader(payload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !srv.p115.HasCookie || srv.p115.CookieSealed == "" {
		t.Fatalf("expected legacy plaintext cookie auto-sealed and preserved, got %+v", srv.p115)
	}
}

func TestTempSiblingMatchesOnlySameArchive(t *testing.T) {
	d := t.TempDir()
	a := filepath.Join(d, "movie.zip")
	_ = os.WriteFile(a, []byte("zip"), 0o644)
	// Unrelated downloading file in same dir must NOT block movie.zip
	_ = os.WriteFile(filepath.Join(d, "other_show.mkv.!qB"), []byte("tmp"), 0o644)
	if hasInProgressTempSibling(a, []string{a}) {
		t.Fatal("unrelated .!qB file should not block movie.zip")
	}
	// Matching temp file for movie.zip MUST block it
	_ = os.WriteFile(filepath.Join(d, "movie.zip.part"), []byte("tmp"), 0o644)
	if !hasInProgressTempSibling(a, []string{a}) {
		t.Fatal("matching movie.zip.part should block movie.zip")
	}
}

func TestConfigSymlinkEscapeBlocked(t *testing.T) {
	base := t.TempDir()
	media := filepath.Join(base, "media")
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	_ = os.MkdirAll(media, 0o755)
	_ = os.MkdirAll(work, 0o755)
	_ = os.MkdirAll(outside, 0o755)
	link := filepath.Join(media, "escape_out")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink privilege unavailable on Windows: %v", err)
		}
		t.Fatalf("symlink: %v", err)
	}

	srv := newTestServer(t, media, work)
	payload, _ := json.Marshal(map[string]any{
		"local": map[string]any{"media_root": media, "work_dir": work, "extract_output": link, "min_free_space_gb": 5},
	})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/paths", bytes.NewReader(payload)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when extract_output is escaping symlink, got %d: %s", rec.Code, rec.Body.String())
	}
}
