package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

func newTestServerForSwarmQA(t *testing.T, distFS fstest.MapFS) *Server {
	t.Helper()
	st, err := storage.Open(t.TempDir() + "/loom.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return NewServer(config.Config{DataDir: t.TempDir(), Version: "v0.1.0"}, st, events.NewBus(), distFS)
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

func TestSwarmQA_WorkbenchCollisionFallbackToReqSourceCID(t *testing.T) {
	srv := newTestServerForSwarmQA(t, fstest.MapFS{"index.html": {Data: []byte("<html></html>")}})
	cli, err := p115.NewClient("UID=1; CID=2; SEID=3", srv.gov)
	if err != nil {
		t.Fatalf("new p115 client: %v", err)
	}
	srv.mu.Lock()
	srv.client = cli
	srv.mu.Unlock()

	_, code, err := srv.executeWorkbenchPlan(context.Background(), workbenchExecuteRequest{
		SourceCID: "root_cid_999",
		OutputCID: "",
		Items: []WorkbenchPlanItem{
			{
				FID:          "f1",
				SourceCID:    "child_a",
				OriginalName: "alpha.mp4",
				ProposedName: "same.mp4",
				TargetSubdir: "合集",
				ActionType:   "move",
				Selected:     true,
			},
			{
				FID:          "f2",
				SourceCID:    "child_b",
				OriginalName: "beta.mp4",
				ProposedName: "same.mp4",
				TargetSubdir: "合集",
				ActionType:   "move",
				Selected:     true,
			},
		},
	})
	if err == nil || code != http.StatusBadRequest {
		t.Fatalf("expected 400 collision error when OutputCID is empty and req.SourceCID merges destinations, got code=%d err=%v", code, err)
	}
	if !strings.Contains(err.Error(), "重名冲突") {
		t.Fatalf("expected collision error message, got %q", err.Error())
	}
}
