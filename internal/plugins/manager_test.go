package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/storage"
)

type testHost struct {
	store *storage.Store
	bus   *events.Bus
}

func (h *testHost) Store() *storage.Store { return h.store }
func (h *testHost) Bus() *events.Bus      { return h.bus }
func (h *testHost) WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func (h *testHost) DecodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes)).Decode(dst)
}

func TestPluginManagerAndMediaServerLifecycle(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	host := &testHost{store: st, bus: events.NewBus()}

	mgr := NewDefaultManager()
	cat := mgr.Catalog()
	found := false
	for _, c := range cat {
		if c.ID == "media_server" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected media_server plugin in Catalog(), got %d items", len(cat))
	}

	mux := http.NewServeMux()
	mgr.RegisterAllRoutes(mux, host)

	// Mock Jellyfin server
	refreshed := false
	var gotToken string
	jf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/Library/Refresh" {
			refreshed = true
			gotToken = r.Header.Get("X-Emby-Token")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer jf.Close()

	// 1. Save config
	saveBody, _ := json.Marshal(map[string]any{
		"enabled":            true,
		"server_type":        "jellyfin",
		"endpoint":           jf.URL,
		"api_key":            "jf-secret-token",
		"refresh_on_archive": true,
		"refresh_on_extract": true,
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/media-server", bytes.NewReader(saveBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT media-server expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Status should be active
	statuses := mgr.Statuses(context.Background(), host)
	if statuses["media_server"]["state"] != "active" {
		t.Fatalf("expected active status, got %+v", statuses["media_server"])
	}

	// 3. Trigger manual refresh
	recRef := httptest.NewRecorder()
	mux.ServeHTTP(recRef, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/media-server/refresh", nil))
	if recRef.Code != http.StatusOK || !refreshed || gotToken != "jf-secret-token" {
		t.Fatalf("refresh failed: code=%d refreshed=%v token=%q", recRef.Code, refreshed, gotToken)
	}

	// 4. Changing endpoint host without supplying api_key must clear old sealed key
	chgBody, _ := json.Marshal(map[string]any{
		"enabled":     true,
		"server_type": "jellyfin",
		"endpoint":    "http://evil.example.com",
	})
	recChg := httptest.NewRecorder()
	mux.ServeHTTP(recChg, httptest.NewRequest(http.MethodPut, "/api/v1/plugins/media-server", bytes.NewReader(chgBody)))
	if recChg.Code != http.StatusOK {
		t.Fatalf("PUT host change expected 200, got %d", recChg.Code)
	}
	var chgResp struct {
		Config MediaServerConfig `json:"config"`
	}
	_ = json.Unmarshal(recChg.Body.Bytes(), &chgResp)
	if chgResp.Config.HasAPIKey {
		t.Fatalf("expected old API key cleared when endpoint host changed")
	}
}
