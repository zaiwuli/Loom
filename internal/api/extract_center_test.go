package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	if tr.observe("/media/a.zip", 0, oldMT, now, 45*time.Second) {
		t.Fatal("zero-size file should not trigger")
	}
	// First observation never triggers
	if tr.observe("/media/a.zip", 1024, oldMT, now, 45*time.Second) {
		t.Fatal("first observation should not trigger")
	}
	// Changing size resets stability counter
	if tr.observe("/media/a.zip", 2048, oldMT, now, 45*time.Second) {
		t.Fatal("growing file should reset stability counter")
	}
	// Same size + old mtime on 2nd consecutive poll triggers once
	if !tr.observe("/media/a.zip", 2048, oldMT, now, 45*time.Second) {
		t.Fatal("expected stable file to trigger on 2nd consecutive poll")
	}
	// Already triggered file does not re-trigger
	if tr.observe("/media/a.zip", 2048, oldMT, now, 45*time.Second) {
		t.Fatal("already triggered file should not trigger again")
	}
	// Too-fresh mtime (< minAge) does not trigger even on 2nd poll
	_ = tr.observe("/media/b.zip", 4096, freshMT, now, 45*time.Second)
	if tr.observe("/media/b.zip", 4096, freshMT, now, 45*time.Second) {
		t.Fatal("file newer than minAge should wait")
	}
}
