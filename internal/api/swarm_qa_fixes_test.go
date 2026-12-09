package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/storage"
)

func newTestServerForSwarmQA(t *testing.T, distFS fstest.MapFS) *Server {
	t.Helper()
	st, err := storage.Open(t.TempDir() + "/loom.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return NewServer(config.Config{DataDir: t.TempDir(), Version: "v2.0.0"}, st, events.NewBus(), distFS)
}

func TestSwarmQA_ManifestWebmanifestContentType(t *testing.T) {
	srv := newTestServerForSwarmQA(t, fstest.MapFS{
		"index.html":           {Data: []byte("<html></html>")},
		"manifest.webmanifest": {Data: []byte(`{"name":"云锦"}`)},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.HasPrefix(ct, "application/manifest+json") {
		t.Fatalf("expected application/manifest+json, got %q", ct)
	}
}
