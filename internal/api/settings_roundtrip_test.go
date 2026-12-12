package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestP115CookieUpdatePreservesRootOfflineAndScanDepth(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	if err := srv.store.SetJSON(ctx, "p115_config", P115Config{
		CloudRootCID:  "100",
		CloudRootName: "我的媒体",
		OfflineCID:    "111",
		OfflineName:   "离线下载",
		ScanDepth:     4,
	}); err != nil {
		t.Fatalf("seed p115: %v", err)
	}
	srv.reloadP115(ctx)

	body := `{"cookie":"UID=1_A1_1; CID=abc; SEID=xyz; KID=1"}`
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/p115", bytes.NewBufferString(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	srv.mu.RLock()
	got := srv.p115
	srv.mu.RUnlock()
	if !got.HasCookie {
		t.Fatal("expected cookie to be marked present")
	}
	if got.CloudRootCID != "100" || got.CloudRootName != "我的媒体" {
		t.Fatalf("cookie-only update must preserve root, got %q/%q", got.CloudRootCID, got.CloudRootName)
	}
	if got.OfflineCID != "111" || got.OfflineName != "离线下载" {
		t.Fatalf("cookie-only update must preserve offline dir, got %q/%q", got.OfflineCID, got.OfflineName)
	}
	if got.ScanDepth != 4 {
		t.Fatalf("cookie-only update must preserve scan depth, got %d", got.ScanDepth)
	}
}

func TestPathsCenterRoundTripKeepsCloudNames(t *testing.T) {
	media := t.TempDir()
	work := t.TempDir()
	srv := newTestServer(t, media, work)

	payload := map[string]any{
		"p115": map[string]any{
			"cloud_root_cid":  "1001",
			"cloud_root_name": "根目录",
			"offline_cid":     "1002",
			"offline_name":    "离线下载",
		},
		"unpack": map[string]any{
			"extract_output_cid":  "1003",
			"extract_output_name": "解压输出",
		},
		"local": map[string]any{
			"media_root":        media,
			"work_dir":          work,
			"extract_output":    filepath.Join(media, "out"),
			"min_free_space_gb": 5,
		},
		"sources": []map[string]any{
			{"kind": "cloud_115", "name": "监控", "target": "1003", "enabled": true},
		},
	}
	raw, _ := json.Marshal(payload)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/paths", bytes.NewReader(raw)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/settings/paths", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got PathsCenterPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.P115.CloudRootCID != "1001" || got.P115.CloudRootName != "根目录" {
		t.Fatalf("cloud root round-trip mismatch: %+v", got.P115)
	}
	if got.P115.OfflineCID != "1002" || got.P115.OfflineName != "离线下载" {
		t.Fatalf("offline dir round-trip mismatch: %+v", got.P115)
	}
	if got.Unpack.ExtractOutputCID != "1003" || got.Unpack.ExtractOutputName != "解压输出" {
		t.Fatalf("extract dir round-trip mismatch: %+v", got.Unpack)
	}
	if len(got.Sources) != 1 || got.Sources[0].Target != "1003" {
		t.Fatalf("sources round-trip mismatch: %+v", got.Sources)
	}
}

func TestInitCloudDirsWithout115Connection(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/p115/init-dirs", bytes.NewBufferString(`{}`)))
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestInitCloudDirsFailurePreservesStoredRoot(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	if err := srv.store.SetJSON(ctx, "p115_config", P115Config{
		HasCookie:     true,
		CloudRootCID:  "100",
		CloudRootName: "旧根目录",
		OfflineCID:    "111",
		OfflineName:   "离线下载",
	}); err != nil {
		t.Fatalf("seed p115: %v", err)
	}
	srv.reloadP115(ctx)
	srv.linkP115Override = &fakeLinkP115Ops{ensureErr: errors.New("boom")}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/p115/init-dirs", bytes.NewBufferString(`{"root_cid":"200","root_name":"新根目录"}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}

	srv.mu.RLock()
	gotRoot, gotOffline := srv.p115.CloudRootCID, srv.p115.OfflineCID
	srv.mu.RUnlock()
	if gotRoot != "100" || gotOffline != "111" {
		t.Fatalf("failed init must not change config, got root=%q offline=%q", gotRoot, gotOffline)
	}
}
