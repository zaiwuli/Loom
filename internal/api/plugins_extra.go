package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type SourceItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // cloud_115 | local_dir
	Name    string `json:"name"`
	Target  string `json:"target"` // 115 CID or local path
	Enabled bool   `json:"enabled"`
}

type SourcesConfig struct {
	Items []SourceItem `json:"items"`
}

type TelegramConfig struct {
	Enabled        bool   `json:"enabled"`
	BotToken       string `json:"bot_token,omitempty"`
	BotTokenSealed string `json:"bot_token_sealed,omitempty"`
	ClearToken     bool   `json:"clear_token,omitempty"`
	HasToken       bool   `json:"has_token"`
	ChatID         string `json:"chat_id"`
	APIBase        string `json:"api_base,omitempty"`
	ProxyURL       string `json:"proxy_url,omitempty"`
	BotMenu        bool   `json:"bot_menu"`
	NotifyDone     bool   `json:"notify_done"`
	NotifyFailed   bool   `json:"notify_failed"`
}

type WebhookConfig struct {
	Enabled      bool   `json:"enabled"`
	Preset       string `json:"preset"` // bark | wecom | feishu | custom
	URL          string `json:"url"`
	Secret       string `json:"secret,omitempty"`
	SecretSealed string `json:"secret_sealed,omitempty"`
	ClearSecret  bool   `json:"clear_secret,omitempty"`
	HasSecret    bool   `json:"has_secret"`
	NotifyDone   bool   `json:"notify_done"`
	NotifyFailed bool   `json:"notify_failed"`
}

type APITokenRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	Hash      string `json:"hash,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

func (s *Server) handleGetSources(w http.ResponseWriter, r *http.Request) {
	cfg := SourcesConfig{Items: []SourceItem{}}
	_, _ = s.store.GetJSON(r.Context(), "sources_config", &cfg)
	if cfg.Items == nil {
		cfg.Items = []SourceItem{}
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutSources(w http.ResponseWriter, r *http.Request) {
	var req SourcesConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	clean := make([]SourceItem, 0, len(req.Items))
	for i, it := range req.Items {
		target := strings.TrimSpace(it.Target)
		if target == "" {
			continue
		}
		if strings.TrimSpace(it.ID) == "" {
			it.ID = fmt.Sprintf("src_%d_%d", time.Now().Unix(), i)
		}
		if it.Kind != "local_dir" {
			it.Kind = "cloud_115"
		} else {
			cleanedTarget, vErr := s.validateLocalSourcePath(target)
			if vErr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": vErr.Error()})
				return
			}
			target = cleanedTarget
		}
		if strings.TrimSpace(it.Name) == "" {
			it.Name = target
		}
		it.Target = target
		clean = append(clean, it)
	}
	req.Items = clean
	if err := s.store.SetJSON(r.Context(), "sources_config", req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "plugins", "info", fmt.Sprintf("已更新监控来源配置（共 %d 个来源）", len(clean)))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": clean})
}

func (s *Server) loadTelegramConfig(ctx context.Context) (TelegramConfig, string) {
	cfg := TelegramConfig{NotifyDone: true, NotifyFailed: true}
	_, _ = s.store.GetJSON(ctx, "telegram_config", &cfg)
	plain := ""
	if cfg.BotTokenSealed != "" {
		if dec, err := s.store.OpenString(cfg.BotTokenSealed); err == nil {
			plain = strings.TrimSpace(dec)
		}
	} else if legacyPlain := strings.TrimSpace(cfg.BotToken); legacyPlain != "" {
		// Transparently migrate any legacy plaintext BotToken into AES-256-GCM sealed storage.
		plain = legacyPlain
		if sealed, err := s.store.SealString(plain); err == nil {
			migrated := cfg
			migrated.BotToken = ""
			migrated.BotTokenSealed = sealed
			migrated.HasToken = true
			_ = s.store.SetJSON(ctx, "telegram_config", migrated)
		}
	}
	// Never echo plaintext or sealed token back to API consumers.
	cfg.BotToken = ""
	cfg.BotTokenSealed = ""
	cfg.ClearToken = false
	cfg.HasToken = plain != ""
	return cfg, plain
}

func (s *Server) handleGetTelegram(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.loadTelegramConfig(r.Context())
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutTelegram(w http.ResponseWriter, r *http.Request) {
	var req TelegramConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	apiBase, baseErr := validateHTTPURL(req.APIBase)
	if baseErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Telegram 反代地址无效：" + baseErr.Error()})
		return
	}
	proxyURL := strings.TrimSpace(req.ProxyURL)
	if proxyURL != "" {
		if pu, err := url.Parse(proxyURL); err != nil || (pu.Scheme != "http" && pu.Scheme != "https" && pu.Scheme != "socks5") || pu.Host == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "代理地址仅支持 http://、https:// 或 socks5://"})
			return
		}
	}

	oldCfg, existingToken := s.loadTelegramConfig(r.Context())
	tokenToSave := existingToken
	if req.ClearToken {
		tokenToSave = ""
	} else if incoming := strings.TrimSpace(req.BotToken); incoming != "" {
		tokenToSave = incoming
	} else if !sameURLHost(oldCfg.APIBase, apiBase) || strings.TrimSpace(oldCfg.ProxyURL) != proxyURL {
		// Prevent exfiltrating previously stored Bot Token to a newly changed api_base or proxy_url.
		tokenToSave = ""
	}

	save := TelegramConfig{
		Enabled:      req.Enabled,
		ChatID:       strings.TrimSpace(req.ChatID),
		APIBase:      apiBase,
		ProxyURL:     proxyURL,
		BotMenu:      req.BotMenu,
		NotifyDone:   req.NotifyDone,
		NotifyFailed: req.NotifyFailed,
		HasToken:     tokenToSave != "",
	}
	if tokenToSave != "" {
		sealed, err := s.store.SealString(tokenToSave)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		save.BotTokenSealed = sealed
	}
	if err := s.store.SetJSON(r.Context(), "telegram_config", save); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if save.Enabled && save.BotMenu && tokenToSave != "" {
		go s.syncTelegramBotMenu(save, tokenToSave)
	}
	save.BotToken = ""
	save.BotTokenSealed = ""
	s.store.AppendLog(r.Context(), "notify", "info", "已加密保存 Telegram 机器人通知配置")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": save})
}

func (s *Server) handleTestTelegram(w http.ResponseWriter, r *http.Request) {
	cfg, token := s.loadTelegramConfig(r.Context())
	if token == "" || cfg.ChatID == "" {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先填写并保存 Bot Token 与 Chat ID"})
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"chat_id": cfg.ChatID,
		"text":    "Loom 测试通知：Telegram 机器人连接正常，后续将按配置推送离线与解压任务状态。",
	})
	endpoint := telegramSendEndpoint(cfg.APIBase, token)
	hc := buildProxyHTTPClient(cfg.ProxyURL, 12*time.Second)
	resp, err := hc.Post(endpoint, "application/json", bytes.NewReader(payload))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "连接 Telegram 失败：" + scrubTelegramToken(err.Error(), token)})
		return
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("Telegram 返回 HTTP %d（请检查 Bot Token、Chat ID 或反代配置）", resp.StatusCode)})
		return
	}
	s.store.AppendLog(r.Context(), "notify", "info", "Telegram 测试通知发送成功")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) loadWebhookConfig(ctx context.Context) (WebhookConfig, string) {
	cfg := WebhookConfig{Preset: "bark", NotifyDone: true, NotifyFailed: true}
	_, _ = s.store.GetJSON(ctx, "webhook_config", &cfg)
	plain := ""
	if cfg.SecretSealed != "" {
		if dec, err := s.store.OpenString(cfg.SecretSealed); err == nil {
			plain = strings.TrimSpace(dec)
		}
	}
	cfg.HasSecret = plain != ""
	cfg.Secret = ""
	cfg.SecretSealed = ""
	cfg.ClearSecret = false
	return cfg, plain
}

func (s *Server) handleGetWebhook(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.loadWebhookConfig(r.Context())
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutWebhook(w http.ResponseWriter, r *http.Request) {
	var req WebhookConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	oldWhCfg, oldSecret := s.loadWebhookConfig(r.Context())
	cleanURL, urlErr := validateHTTPURL(req.URL)
	if urlErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": urlErr.Error()})
		return
	}
	sec := oldSecret
	if req.ClearSecret {
		sec = ""
	} else if t := strings.TrimSpace(req.Secret); t != "" {
		sec = t
	} else if !sameURLHost(oldWhCfg.URL, cleanURL) {
		sec = ""
	}
	preset := req.Preset
	if preset != "bark" && preset != "wecom" && preset != "feishu" && preset != "custom" {
		preset = "bark"
	}
	save := WebhookConfig{
		Enabled:      req.Enabled,
		Preset:       preset,
		URL:          cleanURL,
		NotifyDone:   req.NotifyDone,
		NotifyFailed: req.NotifyFailed,
		HasSecret:    sec != "",
	}
	if sec != "" {
		sealed, err := s.store.SealString(sec)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		save.SecretSealed = sealed
	}
	if err := s.store.SetJSON(r.Context(), "webhook_config", save); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	save.SecretSealed = ""
	s.store.AppendLog(r.Context(), "notify", "info", "已保存 Webhook 回调配置（"+preset+"）")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": save})
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	cfg, secret := s.loadWebhookConfig(r.Context())
	if cfg.URL == "" {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先填写并保存回调 URL"})
		return
	}
	var body []byte
	switch cfg.Preset {
	case "wecom":
		body, _ = json.Marshal(map[string]any{"msgtype": "text", "text": map[string]string{"content": "Loom 测试通知：Webhook 回调连接正常"}})
	case "feishu":
		body, _ = json.Marshal(map[string]any{"msg_type": "text", "content": map[string]string{"text": "Loom 测试通知：Webhook 回调连接正常"}})
	default:
		body, _ = json.Marshal(map[string]any{"title": "Loom 通知测试", "body": "Webhook 回调连接正常", "source": "Loom"})
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "构造 Webhook 请求失败：" + err.Error()})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("X-Webhook-Secret", secret)
	}
	hc := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := hc.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "请求 Webhook 失败：" + err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("Webhook 返回 HTTP %d", resp.StatusCode)})
		return
	}
	s.store.AppendLog(r.Context(), "notify", "info", "Webhook 测试通知发送成功")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	var list []APITokenRecord
	_, _ = s.store.GetJSON(r.Context(), "api_tokens", &list)
	out := make([]APITokenRecord, 0, len(list))
	for _, t := range list {
		t.Hash = ""
		out = append(out, t)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "外部访问令牌"
	}
	rawBytes := make([]byte, 24)
	if _, err := rand.Read(rawBytes); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	plain := "loom_" + hex.EncodeToString(rawBytes)
	sum := sha256.Sum256([]byte(plain))
	rec := APITokenRecord{
		ID:        fmt.Sprintf("tok_%d", time.Now().UnixNano()),
		Name:      name,
		Prefix:    plain[:12] + "…",
		Hash:      hex.EncodeToString(sum[:]),
		CreatedAt: time.Now().Unix(),
	}
	var list []APITokenRecord
	_, _ = s.store.GetJSON(r.Context(), "api_tokens", &list)
	list = append([]APITokenRecord{rec}, list...)
	if err := s.store.SetJSON(r.Context(), "api_tokens", list); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.invalidateAPITokensCache()
	rec.Hash = ""
	s.store.AppendLog(r.Context(), "system", "info", "已创建外部 API 访问令牌："+name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": plain, "record": rec})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var list []APITokenRecord
	_, _ = s.store.GetJSON(r.Context(), "api_tokens", &list)
	next := make([]APITokenRecord, 0, len(list))
	for _, t := range list {
		if t.ID != id {
			next = append(next, t)
		}
	}
	if err := s.store.SetJSON(r.Context(), "api_tokens", next); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.invalidateAPITokensCache()
	s.store.AppendLog(r.Context(), "system", "info", "已吊销外部 API 令牌")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearLogs(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// notifyEvent dispatches real-time Telegram & Webhook alerts when enabled by user config.
func (s *Server) notifyEvent(ctx context.Context, category, title, text string) {
	s.notifyEventFields(ctx, category, notifyMessage{Title: title, Summary: text})
}

// notifyEventFields is the structured dispatch path: Telegram receives the
// unified HTML template (formatTelegramHTML), webhook receivers get plain
// text. Category is "done" or "failed" and gates each channel's toggles.
func (s *Server) notifyEventFields(ctx context.Context, category string, msg notifyMessage) {
	if s.notifyOverride != nil {
		s.notifyOverride(category, msg)
		return
	}
	// Telegram and webhook dispatch run independently: Telegram retries can
	// take tens of seconds and must not delay webhook delivery.
	s.safeGo("notify_telegram", func() { s.sendTelegramNotify(category, msg) })
	s.safeGo("notify_webhook", func() { s.sendWebhookNotify(category, msg) })
}

func (s *Server) sendTelegramNotify(category string, msg notifyMessage) {
	tgCtx, tgCancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer tgCancel()
	tgCfg, tgToken := s.loadTelegramConfig(tgCtx)
	tgAllow := tgCfg.Enabled && tgToken != "" && tgCfg.ChatID != "" &&
		((category == "done" && tgCfg.NotifyDone) ||
			(category == "failed" && tgCfg.NotifyFailed))
	if !tgAllow {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"chat_id":    tgCfg.ChatID,
		"text":       formatTelegramHTML(msg),
		"parse_mode": "HTML",
	})
	endpoint := telegramSendEndpoint(tgCfg.APIBase, tgToken)
	hc := buildProxyHTTPClient(tgCfg.ProxyURL, 12*time.Second)
	var lastErr error
	for attempt, wait := range []time.Duration{0, 2 * time.Second, 6 * time.Second} {
		if attempt > 0 {
			select {
			case <-tgCtx.Done():
				lastErr = tgCtx.Err()
			case <-time.After(wait):
			}
			if lastErr != nil {
				break
			}
		}
		req, rerr := http.NewRequestWithContext(tgCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if rerr != nil {
			lastErr = rerr
			break
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			lastErr = nil
			break
		}
		// Non-2xx: capture a truncated, token-scrubbed snippet for the log.
		// 4xx responses will not succeed on retry — stop immediately.
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, scrubTelegramToken(strings.TrimSpace(string(snippet)), tgToken))
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			break
		}
	}
	if lastErr != nil {
		s.store.AppendLog(context.Background(), "notify", "warn", "Telegram 通知发送失败："+truncateRunes(scrubTelegramToken(lastErr.Error(), tgToken), 300))
	}
}

func (s *Server) sendWebhookNotify(category string, msg notifyMessage) {
	whCtx, whCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer whCancel()
	whCfg, whSec := s.loadWebhookConfig(whCtx)
	whAllow := whCfg.Enabled && whCfg.URL != "" &&
		((category == "done" && whCfg.NotifyDone) ||
			(category == "failed" && whCfg.NotifyFailed))
	if !whAllow {
		return
	}
	if _, err := validateHTTPURL(whCfg.URL); err != nil {
		s.store.AppendLog(context.Background(), "notify", "warn", "Webhook URL 无效，跳过发送："+err.Error())
		return
	}
	plain := plainNotifyText(msg)
	plainLines := strings.Split(plain, "\n")
	plainBody := ""
	if len(plainLines) > 1 {
		plainBody = strings.Join(plainLines[1:], "\n")
	}
	source := strings.TrimSpace(msg.Source)
	if source == "" {
		source = "Loom"
	}
	var body []byte
	switch whCfg.Preset {
	case "wecom":
		body, _ = json.Marshal(map[string]any{"msgtype": "text", "text": map[string]string{"content": plain}})
	case "feishu":
		body, _ = json.Marshal(map[string]any{"msg_type": "text", "content": map[string]string{"text": plain}})
	case "bark":
		// Bark JSON push: title carries the status icon, body falls back to
		// the full plain text so it is never empty. Bark's icon field expects
		// an image URL, so emoji icons travel in the title instead.
		barkTitle := strings.TrimSpace(msg.Title)
		if icon := strings.TrimSpace(msg.Icon); icon != "" {
			barkTitle = icon + " " + barkTitle
		}
		barkBody := plainBody
		if strings.TrimSpace(barkBody) == "" {
			barkBody = plain
		}
		payload := map[string]any{"title": barkTitle, "body": barkBody, "source": source}
		if strings.TrimSpace(msg.Event) != "" {
			payload["event"] = msg.Event
		}
		body, _ = json.Marshal(payload)
	default:
		payload := map[string]any{"title": msg.Title, "body": plainBody, "source": source}
		if strings.TrimSpace(msg.Event) != "" {
			payload["event"] = msg.Event
		}
		body, _ = json.Marshal(payload)
	}
	req, err := http.NewRequestWithContext(whCtx, http.MethodPost, whCfg.URL, bytes.NewReader(body))
	if err != nil {
		s.store.AppendLog(context.Background(), "notify", "warn", "构造 Webhook 请求失败："+err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if whSec != "" {
		req.Header.Set("X-Webhook-Secret", whSec)
	}
	hc := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := hc.Do(req)
	if err != nil {
		s.store.AppendLog(context.Background(), "notify", "warn", "Webhook 通知发送失败："+scrubWebhookSecret(err.Error(), whSec))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		s.store.AppendLog(context.Background(), "notify", "warn",
			fmt.Sprintf("Webhook 通知返回 HTTP %d：%s", resp.StatusCode, truncateRunes(scrubWebhookSecret(strings.TrimSpace(string(snippet)), whSec), 200)))
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
}

func scrubWebhookSecret(msg, secret string) string {
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "<redacted>")
	}
	return msg
}

func scrubTelegramToken(msg, token string) string {
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "<redacted>")
		msg = strings.ReplaceAll(msg, url.PathEscape(token), "<redacted>")
	}
	return msg
}

func telegramAPIEndpoint(apiBase, token, method string) string {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	return fmt.Sprintf("%s/bot%s/%s", base, url.PathEscape(token), method)
}

func telegramSendEndpoint(apiBase, token string) string {
	return telegramAPIEndpoint(apiBase, token, "sendMessage")
}

var (
	proxyTransportMu    sync.Mutex
	proxyTransportCache = map[string]*http.Transport{}
)

func getSharedProxyTransport(proxyRaw string) *http.Transport {
	p := strings.TrimSpace(proxyRaw)
	if p == "" {
		return nil
	}
	proxyTransportMu.Lock()
	defer proxyTransportMu.Unlock()
	if tr, ok := proxyTransportCache[p]; ok {
		return tr
	}
	pu, err := url.Parse(p)
	if err != nil {
		return nil
	}
	if len(proxyTransportCache) >= 8 {
		for k, old := range proxyTransportCache {
			old.CloseIdleConnections()
			delete(proxyTransportCache, k)
		}
	}
	tr := &http.Transport{
		Proxy:               http.ProxyURL(pu),
		MaxIdleConns:        10,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	proxyTransportCache[p] = tr
	return tr
}

func buildProxyHTTPClient(proxyRaw string, timeout time.Duration) *http.Client {
	hc := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		// Never follow redirects on outbound notification/API calls: a
		// redirect could leak Authorization/Cookie headers to another host.
		return http.ErrUseLastResponse
	}}
	if tr := getSharedProxyTransport(proxyRaw); tr != nil {
		hc.Transport = tr
	}
	return hc
}

func sameURLHost(a, b string) bool {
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
