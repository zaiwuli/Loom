package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
)

const mediaServerStoreKey = "plugin_media_server_config"

type MediaServerConfig struct {
	Enabled         bool   `json:"enabled"`
	ServerType      string `json:"server_type"` // jellyfin | emby
	Endpoint        string `json:"endpoint"`
	APIKey          string `json:"api_key,omitempty"`
	APIKeySealed    string `json:"api_key_sealed,omitempty"`
	HasAPIKey       bool   `json:"has_api_key"`
	RefreshOnArchive bool  `json:"refresh_on_archive"`
	RefreshOnExtract bool  `json:"refresh_on_extract"`
}

// MediaServerPlugin is a self-contained modular built-in plugin that notifies Jellyfin/Emby
// to refresh its library when Loom completes an archive or extraction task.
type MediaServerPlugin struct {
	httpClient *http.Client
	mu         sync.Mutex
	lastFired  time.Time
}

func NewMediaServerPlugin() *MediaServerPlugin {
	return &MediaServerPlugin{
		httpClient: &http.Client{Timeout: 12 * time.Second},
	}
}

func (p *MediaServerPlugin) Meta() PluginMeta {
	return PluginMeta{
		ID:       "media_server",
		Category: "notify",
		Name:     "媒体库自动刷新",
		Desc:     "归档或解压完成后自动通知 Jellyfin / Emby 刷新媒体库",
		Icon:     "film",
		Color:    "violet",
		Core:     false,
		Ready:    true,
	}
}

func (p *MediaServerPlugin) loadConfig(ctx context.Context, host Host) (MediaServerConfig, string) {
	cfg := MediaServerConfig{
		ServerType:       "jellyfin",
		RefreshOnArchive: true,
		RefreshOnExtract: true,
	}
	_, _ = host.Store().GetJSON(ctx, mediaServerStoreKey, &cfg)
	if cfg.ServerType != "emby" {
		cfg.ServerType = "jellyfin"
	}
	plain := ""
	if cfg.APIKeySealed != "" {
		if dec, err := host.Store().OpenString(cfg.APIKeySealed); err == nil {
			plain = strings.TrimSpace(dec)
		}
	}
	cfg.HasAPIKey = plain != ""
	cfg.APIKey = ""
	cfg.APIKeySealed = ""
	return cfg, plain
}

func (p *MediaServerPlugin) Status(ctx context.Context, host Host) Status {
	cfg, key := p.loadConfig(ctx, host)
	if cfg.Enabled && cfg.Endpoint != "" && key != "" {
		name := "Jellyfin"
		if cfg.ServerType == "emby" {
			name = "Emby"
		}
		return Status{State: "active", Label: name + " 已启用"}
	}
	return Status{State: "off", Label: "未启用"}
}

func (p *MediaServerPlugin) RegisterRoutes(mux *http.ServeMux, host Host) {
	mux.HandleFunc("GET /api/v1/plugins/media-server", func(w http.ResponseWriter, r *http.Request) {
		cfg, _ := p.loadConfig(r.Context(), host)
		host.WriteJSON(w, http.StatusOK, cfg)
	})

	mux.HandleFunc("PUT /api/v1/plugins/media-server", func(w http.ResponseWriter, r *http.Request) {
		var req MediaServerConfig
		if err := host.DecodeJSON(w, r, 32*1024, &req); err != nil {
			host.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
			return
		}
		oldCfg, oldKey := p.loadConfig(r.Context(), host)
		ep := strings.TrimRight(strings.TrimSpace(req.Endpoint), "/")
		if ep != "" {
			u, err := url.Parse(ep)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				host.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的媒体服务器地址，仅支持 http:// 或 https://"})
				return
			}
		}
		keyToSave := oldKey
		if k := strings.TrimSpace(req.APIKey); k != "" {
			keyToSave = k
		} else if !sameEndpointHost(oldCfg.Endpoint, ep) {
			// Changing server host invalidates old sealed API key to prevent credential exfiltration.
			keyToSave = ""
		}

		srvType := "jellyfin"
		if req.ServerType == "emby" {
			srvType = "emby"
		}
		save := MediaServerConfig{
			Enabled:          req.Enabled,
			ServerType:       srvType,
			Endpoint:         ep,
			HasAPIKey:        keyToSave != "",
			RefreshOnArchive: req.RefreshOnArchive,
			RefreshOnExtract: req.RefreshOnExtract,
		}
		if keyToSave != "" {
			sealed, err := host.Store().SealString(keyToSave)
			if err != nil {
				host.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			save.APIKeySealed = sealed
		}
		if err := host.Store().SetJSON(r.Context(), mediaServerStoreKey, save); err != nil {
			host.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		save.APIKeySealed = ""
		host.Store().AppendLog(r.Context(), "plugins", "info", fmt.Sprintf("已保存媒体库自动刷新配置（%s）", srvType))
		host.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "config": save})
	})

	mux.HandleFunc("POST /api/v1/plugins/media-server/refresh", func(w http.ResponseWriter, r *http.Request) {
		cfg, key := p.loadConfig(r.Context(), host)
		if cfg.Endpoint == "" || key == "" {
			host.WriteJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先填写并保存媒体服务器地址与 API Key"})
			return
		}
		if err := p.triggerRefresh(r.Context(), cfg.Endpoint, key); err != nil {
			host.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": "触发刷新失败：" + err.Error()})
			return
		}
		host.Store().AppendLog(r.Context(), "plugins", "info", fmt.Sprintf("已手动触发 %s 媒体库刷新", cfg.ServerType))
		host.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

func (p *MediaServerPlugin) triggerRefresh(ctx context.Context, endpoint, apiKey string) error {
	target := strings.TrimRight(endpoint, "/") + "/Library/Refresh"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Emby-Token", apiKey)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("媒体服务器返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

// Start listens to Loom's event bus and auto-refreshes Jellyfin/Emby with a 30s debounce window.
func (p *MediaServerPlugin) Start(ctx context.Context, host Host) {
	ch, unsub := host.Bus().Subscribe()
	go func() {
		defer unsub()
		for {
			select {
			case <-ctx.Done():
				return
			case raw, open := <-ch:
				if !open {
					return
				}
				var ev events.Event
				if json.Unmarshal(raw, &ev) != nil {
					continue
				}
				cfg, key := p.loadConfig(ctx, host)
				if !cfg.Enabled || cfg.Endpoint == "" || key == "" {
					continue
				}
				shouldRefresh := false
				if cfg.RefreshOnArchive && ev.Topic == "archive" && strings.Contains(ev.Message, "完成") {
					shouldRefresh = true
				}
				if cfg.RefreshOnExtract && ev.Topic == "extract" && strings.Contains(ev.Message, "完成") {
					shouldRefresh = true
				}
				if !shouldRefresh {
					continue
				}
				p.mu.Lock()
				if time.Since(p.lastFired) < 30*time.Second {
					p.mu.Unlock()
					continue
				}
				p.lastFired = time.Now()
				p.mu.Unlock()

				reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
				err := p.triggerRefresh(reqCtx, cfg.Endpoint, key)
				cancel()
				if err != nil {
					host.Store().AppendLog(ctx, "plugins", "warn", fmt.Sprintf("自动刷新 %s 媒体库失败：%v", cfg.ServerType, err))
				} else {
					host.Store().AppendLog(ctx, "plugins", "info", fmt.Sprintf("已自动通知 %s 刷新媒体库", cfg.ServerType))
				}
			}
		}
	}()
}

func sameEndpointHost(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == b {
		return true
	}
	ua, ea := url.Parse(a)
	ub, eb := url.Parse(b)
	if ea != nil || eb != nil {
		return false
	}
	return strings.EqualFold(ua.Host, ub.Host)
}
