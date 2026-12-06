package plugins

import (
	"context"
	"net/http"
	"sync"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/storage"
)

// Status describes a plugin's live badge shown in the Plugin Center.
type Status struct {
	State string `json:"state"` // active | idle | off
	Label string `json:"label"`
}

// Host exposes the narrow set of core Loom services a built-in plugin may use,
// decoupling plugins from internal/api.Server internals.
type Host interface {
	Store() *storage.Store
	Bus() *events.Bus
	WriteJSON(w http.ResponseWriter, code int, v any)
	DecodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error
}

// Plugin is the standardized interface for modular built-in Loom plugins.
// Adding a new feature only requires implementing this interface in internal/plugins/
// and registering it once in NewDefaultManager().
type Plugin interface {
	Meta() PluginMeta
	RegisterRoutes(mux *http.ServeMux, host Host)
	Status(ctx context.Context, host Host) Status
}

// BackgroundPlugin is an optional interface for plugins that subscribe to events
// or run lightweight background tasks.
type BackgroundPlugin interface {
	Plugin
	Start(ctx context.Context, host Host)
}

// Manager holds all modular built-in plugins registered at startup.
type Manager struct {
	mu      sync.RWMutex
	order   []string
	plugins map[string]Plugin
}

func NewManager() *Manager {
	return &Manager{
		plugins: make(map[string]Plugin),
	}
}

// NewDefaultManager constructs the Manager with all modular built-in plugins registered.
// Register new built-in plugins here (1 line per plugin).
func NewDefaultManager() *Manager {
	m := NewManager()
	m.Register(NewMediaServerPlugin())
	return m
}

func (m *Manager) Register(p Plugin) {
	if p == nil {
		return
	}
	meta := p.Meta()
	if meta.ID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.plugins[meta.ID]; !exists {
		m.order = append(m.order, meta.ID)
	}
	m.plugins[meta.ID] = p
}

// Catalog returns the full plugin list: legacy static catalog + registered modular plugins (deduplicated by ID).
func (m *Manager) Catalog() []PluginMeta {
	base := Catalog()
	seen := make(map[string]int, len(base))
	for i, item := range base {
		seen[item.ID] = i
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, id := range m.order {
		meta := m.plugins[id].Meta()
		if idx, exists := seen[id]; exists {
			base[idx] = meta
		} else {
			seen[id] = len(base)
			base = append(base, meta)
		}
	}
	return base
}

func (m *Manager) RegisterAllRoutes(mux *http.ServeMux, host Host) {
	m.mu.RLock()
	list := make([]Plugin, 0, len(m.order))
	for _, id := range m.order {
		list = append(list, m.plugins[id])
	}
	m.mu.RUnlock()
	for _, p := range list {
		p.RegisterRoutes(mux, host)
	}
}

func (m *Manager) Statuses(ctx context.Context, host Host) map[string]map[string]string {
	m.mu.RLock()
	list := make([]Plugin, 0, len(m.order))
	for _, id := range m.order {
		list = append(list, m.plugins[id])
	}
	m.mu.RUnlock()
	out := make(map[string]map[string]string, len(list))
	for _, p := range list {
		st := p.Status(ctx, host)
		if st.State == "" {
			st.State = "off"
		}
		out[p.Meta().ID] = map[string]string{
			"state": st.State,
			"label": st.Label,
		}
	}
	return out
}

func (m *Manager) StartBackground(ctx context.Context, host Host) {
	m.mu.RLock()
	list := make([]Plugin, 0, len(m.order))
	for _, id := range m.order {
		list = append(list, m.plugins[id])
	}
	m.mu.RUnlock()
	for _, p := range list {
		if bg, ok := p.(BackgroundPlugin); ok {
			bg.Start(ctx, host)
		}
	}
}
