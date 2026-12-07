package plugins

import (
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

type dummyPlugin struct {
	started bool
}

func (d *dummyPlugin) Meta() PluginMeta {
	return PluginMeta{ID: "dummy_ext", Category: "notify", Name: "示例扩展", Desc: "测试插件", Icon: "box", Color: "blue", Ready: true}
}

func (d *dummyPlugin) RegisterRoutes(mux *http.ServeMux, host Host) {
	mux.HandleFunc("GET /api/v1/plugins/dummy-ext", func(w http.ResponseWriter, r *http.Request) {
		host.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

func (d *dummyPlugin) Status(_ context.Context, _ Host) Status {
	return Status{State: "active", Label: "运行中"}
}

func (d *dummyPlugin) Start(_ context.Context, _ Host) {
	d.started = true
}

func TestPluginManagerLifecycle(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	host := &testHost{store: st, bus: events.NewBus()}

	mgr := NewDefaultManager()
	dummy := &dummyPlugin{}
	mgr.Register(dummy)

	cat := mgr.Catalog()
	found := false
	for _, c := range cat {
		if c.ID == "dummy_ext" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected dummy_ext in Catalog(), got %d items", len(cat))
	}

	mux := http.NewServeMux()
	mgr.RegisterAllRoutes(mux, host)
	mgr.StartBackground(context.Background(), host)
	if !dummy.started {
		t.Fatal("expected BackgroundPlugin.Start to be invoked")
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/dummy-ext", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from plugin route, got %d", rec.Code)
	}

	statuses := mgr.Statuses(context.Background(), host)
	if statuses["dummy_ext"]["state"] != "active" {
		t.Fatalf("expected active status, got %+v", statuses["dummy_ext"])
	}
}
