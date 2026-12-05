package extract

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPeekRemoteZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"album/01.jpg":   "fake-jpg-data",
		"album/pass.txt": "password=1234",
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry: %v", err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write zip entry: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	payload := buf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "sample.zip", time.Unix(0, 0), bytes.NewReader(payload))
	}))
	defer srv.Close()

	entries, err := PeekRemoteZip(context.Background(), srv.Client(), srv.URL, nil)
	if err != nil {
		t.Fatalf("PeekRemoteZip failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Name] = true
	}
	if !seen["album/01.jpg"] || !seen["album/pass.txt"] {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestPeekRemoteZipRejectsNonRangeServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("plain 200 without range"))
	}))
	defer srv.Close()

	_, err := PeekRemoteZip(context.Background(), srv.Client(), srv.URL, nil)
	if !errors.Is(err, ErrRangeNotSupported) {
		t.Fatalf("expected ErrRangeNotSupported, got %v", err)
	}
}
