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
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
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

type FoldingTarget struct {
	CID  string `json:"cid"`
	Name string `json:"name"`
}

type FoldingConfig struct {
	Enabled      bool            `json:"enabled"`
	KeepDays     int             `json:"keep_days"`
	ParentCID    string          `json:"parent_cid,omitempty"`
	ParentName   string          `json:"parent_name,omitempty"`
	Targets      []FoldingTarget `json:"targets"`
	CleanEmpty   bool            `json:"clean_empty"`
	ArchiveTitle string          `json:"archive_title"`
}

func normalizeFoldingConfig(cfg FoldingConfig) FoldingConfig {
	if cfg.KeepDays <= 0 {
		cfg.KeepDays = 7
	}
	if cfg.KeepDays > 365 {
		cfg.KeepDays = 365
	}
	cfg.ArchiveTitle = strings.TrimSpace(cfg.ArchiveTitle)
	if cfg.ArchiveTitle == "" {
		cfg.ArchiveTitle = "历史归档"
	}
	seen := map[string]struct{}{}
	clean := make([]FoldingTarget, 0, len(cfg.Targets)+1)
	for _, t := range cfg.Targets {
		cid := strings.TrimSpace(t.CID)
		if cid == "" {
			continue
		}
		if _, dup := seen[cid]; dup {
			continue
		}
		seen[cid] = struct{}{}
		clean = append(clean, FoldingTarget{CID: cid, Name: strings.TrimSpace(t.Name)})
	}
	if len(clean) == 0 && strings.TrimSpace(cfg.ParentCID) != "" {
		clean = append(clean, FoldingTarget{
			CID:  strings.TrimSpace(cfg.ParentCID),
			Name: strings.TrimSpace(cfg.ParentName),
		})
	}
	cfg.Targets = clean
	if len(clean) > 0 {
		cfg.ParentCID = clean[0].CID
		cfg.ParentName = clean[0].Name
	} else {
		cfg.ParentCID = ""
		cfg.ParentName = ""
	}
	return cfg
}

type TelegramConfig struct {
	Enabled        bool   `json:"enabled"`
	BotToken       string `json:"bot_token,omitempty"`
	BotTokenSealed string `json:"bot_token_sealed,omitempty"`
	HasToken       bool   `json:"has_token"`
	ChatID         string `json:"chat_id"`
	APIBase        string `json:"api_base,omitempty"`
	ProxyURL       string `json:"proxy_url,omitempty"`
	BotMenu        bool   `json:"bot_menu"`
	NotifyDone     bool   `json:"notify_done"`
	NotifyFailed   bool   `json:"notify_failed"`
	NotifyArchive  bool   `json:"notify_archive"`
}

type WebhookConfig struct {
	Enabled       bool   `json:"enabled"`
	Preset        string `json:"preset"` // bark | wecom | feishu | custom
	URL           string `json:"url"`
	Secret        string `json:"secret,omitempty"`
	SecretSealed  string `json:"secret_sealed,omitempty"`
	HasSecret     bool   `json:"has_secret"`
	NotifyDone    bool   `json:"notify_done"`
	NotifyFailed  bool   `json:"notify_failed"`
	NotifyArchive bool   `json:"notify_archive"`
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

func (s *Server) handleGetSchedules(w http.ResponseWriter, r *http.Request) {
	var list []archive.ScheduleConfig
	_, _ = s.store.GetJSON(r.Context(), "schedules_config", &list)
	if list == nil {
		list = []archive.ScheduleConfig{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) handlePutSchedules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []archive.ScheduleConfig `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	clean := make([]archive.ScheduleConfig, 0, len(req.Items))
	for i, sc := range req.Items {
		if strings.TrimSpace(sc.ID) == "" {
			sc.ID = fmt.Sprintf("sched_%d_%d", time.Now().Unix(), i)
		}
		if strings.TrimSpace(sc.Name) == "" {
			sc.Name = fmt.Sprintf("定时计划 #%d", i+1)
		}
		if strings.TrimSpace(sc.CronExpr) == "" {
			sc.CronExpr = "0 3 * * *"
		}
		if sc.Policy != "auto_safe_only" {
			sc.Policy = "plan_only"
		}
		if sc.Depth <= 0 || sc.Depth > 5 {
			sc.Depth = 3
		}
		if sc.MaxAutoItems <= 0 {
			sc.MaxAutoItems = 50
		}
		clean = append(clean, sc)
	}
	if err := s.store.SetJSON(r.Context(), "schedules_config", clean); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "plugins", "info", fmt.Sprintf("已保存定时自动归档计划（共 %d 条）", len(clean)))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": clean})
}

func (s *Server) handleGetFolding(w http.ResponseWriter, r *http.Request) {
	cfg := FoldingConfig{KeepDays: 7, CleanEmpty: true, ArchiveTitle: "历史归档"}
	_, _ = s.store.GetJSON(r.Context(), "folding_config", &cfg)
	cfg = normalizeFoldingConfig(cfg)
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutFolding(w http.ResponseWriter, r *http.Request) {
	var req FoldingConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	// If caller explicitly sent targets (even empty), do not re-populate from legacy parent_cid.
	if req.Targets != nil && len(req.Targets) == 0 {
		req.ParentCID = ""
		req.ParentName = ""
	}
	req = normalizeFoldingConfig(req)
	if err := s.store.SetJSON(r.Context(), "folding_config", req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "plugins", "info", fmt.Sprintf("已更新日期目录自动折叠策略（保留近 %d 天，共 %d 个目录）", req.KeepDays, len(req.Targets)))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": req})
}

func (s *Server) loadTelegramConfig(ctx context.Context) (TelegramConfig, string) {
	cfg := TelegramConfig{NotifyDone: true, NotifyFailed: true, NotifyArchive: true}
	_, _ = s.store.GetJSON(ctx, "telegram_config", &cfg)
	plain := strings.TrimSpace(cfg.BotToken)
	if plain == "" && cfg.BotTokenSealed != "" {
		if dec, err := s.store.OpenString(cfg.BotTokenSealed); err == nil {
			plain = strings.TrimSpace(dec)
		}
	}
	cfg.BotToken = plain
	cfg.HasToken = plain != ""
	cfg.BotTokenSealed = ""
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
	tokenToSave := strings.TrimSpace(req.BotToken)
	save := TelegramConfig{
		Enabled:       req.Enabled,
		BotToken:      tokenToSave,
		ChatID:        strings.TrimSpace(req.ChatID),
		APIBase:       apiBase,
		ProxyURL:      proxyURL,
		BotMenu:       req.BotMenu,
		NotifyDone:    req.NotifyDone,
		NotifyFailed:  req.NotifyFailed,
		NotifyArchive: req.NotifyArchive,
		HasToken:      tokenToSave != "",
	}
	if err := s.store.SetJSON(r.Context(), "telegram_config", save); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if save.Enabled && save.BotMenu && tokenToSave != "" {
		go s.syncTelegramBotMenu(save, tokenToSave)
	}
	s.store.AppendLog(r.Context(), "notify", "info", "已保存 Telegram 机器人通知配置")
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
		"text":    "Loom 测试通知：Telegram 机器人连接正常，后续将按配置推送任务与归档状态。",
	})
	endpoint := telegramSendEndpoint(cfg.APIBase, token)
	hc := buildProxyHTTPClient(cfg.ProxyURL, 12*time.Second)
	resp, err := hc.Post(endpoint, "application/json", bytes.NewReader(payload))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "连接 Telegram 失败：" + scrubTelegramToken(err.Error(), token)})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		_ = body
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("Telegram 返回 HTTP %d（请检查 Bot Token、Chat ID 或反代配置）", resp.StatusCode)})
		return
	}
	s.store.AppendLog(r.Context(), "notify", "info", "Telegram 测试通知发送成功")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) loadWebhookConfig(ctx context.Context) (WebhookConfig, string) {
	cfg := WebhookConfig{Preset: "bark", NotifyDone: true, NotifyFailed: true, NotifyArchive: true}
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
	sec := oldSecret
	if t := strings.TrimSpace(req.Secret); t != "" {
		sec = t
	} else if !sameURLHost(oldWhCfg.URL, cleanURL) {
		// Changing Webhook host invalidates old sealed secret to prevent credential exfiltration.
		sec = ""
	}
	preset := req.Preset
	if preset != "bark" && preset != "wecom" && preset != "feishu" && preset != "custom" {
		preset = "bark"
	}
	if urlErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": urlErr.Error()})
		return
	}
	save := WebhookConfig{
		Enabled:       req.Enabled,
		Preset:        preset,
		URL:           cleanURL,
		NotifyDone:    req.NotifyDone,
		NotifyFailed:  req.NotifyFailed,
		NotifyArchive: req.NotifyArchive,
		HasSecret:     sec != "",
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
	hc := &http.Client{Timeout: 12 * time.Second}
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
		name = "外部快捷指令令牌"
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
	go func() {
		defer func() { _ = recover() }()
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		// 1. Telegram
		tgCfg, tgToken := s.loadTelegramConfig(bgCtx)
		tgAllow := tgCfg.Enabled && tgToken != "" && tgCfg.ChatID != "" &&
			((category == "done" && tgCfg.NotifyDone) ||
				(category == "failed" && tgCfg.NotifyFailed) ||
				(category == "archive" && tgCfg.NotifyArchive))
		if tgAllow {
			payload, _ := json.Marshal(map[string]any{
				"chat_id": tgCfg.ChatID,
				"text":    title + "\n" + text,
			})
			endpoint := telegramSendEndpoint(tgCfg.APIBase, tgToken)
			hc := buildProxyHTTPClient(tgCfg.ProxyURL, 12*time.Second)
			var lastErr error
			for attempt, wait := range []time.Duration{0, 2 * time.Second, 6 * time.Second} {
				if attempt > 0 {
					time.Sleep(wait)
				}
				resp, err := hc.Post(endpoint, "application/json", bytes.NewReader(payload))
				if err == nil {
					resp.Body.Close()
					if resp.StatusCode >= 200 && resp.StatusCode < 300 {
						lastErr = nil
						break
					}
					lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
				} else {
					lastErr = err
				}
			}
			if lastErr != nil {
				s.store.AppendLog(context.Background(), "notify", "warn", "Telegram 通知发送失败（已重试）："+scrubTelegramToken(lastErr.Error(), tgToken))
			}
		}

		// 2. Webhook
		whCfg, whSec := s.loadWebhookConfig(bgCtx)
		whAllow := whCfg.Enabled && whCfg.URL != "" &&
			((category == "done" && whCfg.NotifyDone) ||
				(category == "failed" && whCfg.NotifyFailed) ||
				(category == "archive" && whCfg.NotifyArchive))
		if whAllow {
			if _, err := validateHTTPURL(whCfg.URL); err != nil {
				return
			}
			var body []byte
			switch whCfg.Preset {
			case "wecom":
				body, _ = json.Marshal(map[string]any{"msgtype": "text", "text": map[string]string{"content": title + "\n" + text}})
			case "feishu":
				body, _ = json.Marshal(map[string]any{"msg_type": "text", "content": map[string]string{"text": title + "\n" + text}})
			default:
				body, _ = json.Marshal(map[string]any{"title": title, "body": text, "source": "Loom"})
			}
			req, err := http.NewRequestWithContext(bgCtx, http.MethodPost, whCfg.URL, bytes.NewReader(body))
			if err == nil {
				req.Header.Set("Content-Type", "application/json")
				if whSec != "" {
					req.Header.Set("X-Webhook-Secret", whSec)
				}
				hc := &http.Client{Timeout: 12 * time.Second}
				if resp, err := hc.Do(req); err == nil {
					resp.Body.Close()
				}
			}
		}
	}()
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

func (s *Server) syncTelegramBotMenu(cfg TelegramConfig, token string) {
	defer func() { _ = recover() }()
	if token == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"commands": []map[string]string{
			{"command": "status", "description": "查看 115 连接与服务运行状态"},
			{"command": "tasks", "description": "查看最近任务列表"},
			{"command": "logs", "description": "查看最近运行日志"},
			{"command": "help", "description": "查看可用快捷指令"},
		},
	})
	hc := buildProxyHTTPClient(cfg.ProxyURL, 12*time.Second)
	resp, err := hc.Post(telegramAPIEndpoint(cfg.APIBase, token, "setMyCommands"), "application/json", bytes.NewReader(payload))
	if err != nil {
		s.store.AppendLog(context.Background(), "notify", "warn", "同步 Telegram 快捷指令菜单失败："+scrubTelegramToken(err.Error(), token))
		return
	}
	resp.Body.Close()
}

func (s *Server) startTelegramBotPoller(ctx context.Context) {
	go func() {
		var offset int64
		var syncedToken string
		for {
			if ctx.Err() != nil {
				return
			}
			cfg, token := s.loadTelegramConfig(ctx)
			if !cfg.Enabled || !cfg.BotMenu || token == "" || strings.TrimSpace(cfg.ChatID) == "" {
				syncedToken = ""
				select {
				case <-ctx.Done():
					return
				case <-time.After(15 * time.Second):
				}
				continue
			}
			if syncedToken != token {
				s.syncTelegramBotMenu(cfg, token)
				syncedToken = token
			}
			nextOffset, err := s.pollTelegramCommandsOnce(ctx, cfg, token, offset)
			if err != nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Second):
				}
				continue
			}
			offset = nextOffset
		}
	}()
}

func (s *Server) pollTelegramCommandsOnce(ctx context.Context, cfg TelegramConfig, token string, offset int64) (int64, error) {
	u := fmt.Sprintf("%s?timeout=25&allowed_updates=%%5B%%22message%%22%%5D", telegramAPIEndpoint(cfg.APIBase, token, "getUpdates"))
	if offset > 0 {
		u += fmt.Sprintf("&offset=%d", offset)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return offset, err
	}
	hc := buildProxyHTTPClient(cfg.ProxyURL, 35*time.Second)
	resp, err := hc.Do(req)
	if err != nil {
		return offset, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return offset, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var res struct {
		OK     bool `json:"ok"`
		Result []struct {
			UpdateID int64 `json:"update_id"`
			Message  *struct {
				Chat struct {
					ID json.Number `json:"id"`
				} `json:"chat"`
				Text string `json:"text"`
			} `json:"message"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&res); err != nil {
		return offset, err
	}
	allowedChat := strings.TrimSpace(cfg.ChatID)
	nextOffset := offset
	for _, upd := range res.Result {
		if upd.UpdateID >= nextOffset {
			nextOffset = upd.UpdateID + 1
		}
		if upd.Message == nil {
			continue
		}
		if strings.TrimSpace(upd.Message.Chat.ID.String()) != allowedChat {
			continue
		}
		reply := s.handleTelegramBotCommand(ctx, upd.Message.Text)
		if reply == "" {
			continue
		}
		payload, _ := json.Marshal(map[string]any{"chat_id": allowedChat, "text": reply})
		if sendResp, serr := buildProxyHTTPClient(cfg.ProxyURL, 12*time.Second).Post(telegramSendEndpoint(cfg.APIBase, token), "application/json", bytes.NewReader(payload)); serr == nil {
			sendResp.Body.Close()
		}
	}
	return nextOffset, nil
}

func (s *Server) handleTelegramBotCommand(ctx context.Context, rawText string) string {
	text := strings.TrimSpace(rawText)
	if !strings.HasPrefix(text, "/") {
		return ""
	}
	cmd := strings.Fields(text)[0]
	if idx := strings.Index(cmd, "@"); idx > 0 {
		cmd = cmd[:idx]
	}
	switch strings.ToLower(cmd) {
	case "/status":
		s.mu.RLock()
		connected := s.client != nil
		s.mu.RUnlock()
		barkCfg := s.loadBarkTriggerConfig(ctx)
		active, _ := s.store.ListActiveOfflineTasks(ctx)
		connText := "未连接"
		if connected {
			connText = "已连接"
		}
		barkText := "未启用"
		if barkCfg.Enabled {
			barkText = fmt.Sprintf("已启用（%ds 窗口）", barkCfg.WindowSec)
		}
		return fmt.Sprintf("织机运行状态\n• 115 网盘：%s\n• 运行时长：%d 分钟\n• 进行中任务：%d\n• Bark 联动：%s",
			connText, int(time.Since(s.startedAt).Minutes()), len(active), barkText)
	case "/tasks":
		items, err := s.store.ListTasks(ctx, 8)
		if err != nil || len(items) == 0 {
			return "暂无任务记录。"
		}
		var b strings.Builder
		b.WriteString("最近任务（最多 8 条）：")
		for _, it := range items {
			b.WriteString(fmt.Sprintf("\n• #%d [%s] %s", it.ID, it.Status, it.Title))
		}
		return b.String()
	case "/logs":
		items, err := s.store.ListLogs(ctx, 8)
		if err != nil || len(items) == 0 {
			return "暂无运行日志。"
		}
		var b strings.Builder
		b.WriteString("最近运行日志（最多 8 条）：")
		for _, it := range items {
			b.WriteString(fmt.Sprintf("\n• [%s/%s] %s", it.Topic, it.Level, it.Message))
		}
		return b.String()
	case "/help", "/start":
		return "织机机器人可用指令：\n/status - 查看服务与 115 连接状态\n/tasks - 查看最近任务\n/logs - 查看最近运行日志\n/help - 查看指令帮助"
	default:
		return ""
	}
}

func buildProxyHTTPClient(proxyRaw string, timeout time.Duration) *http.Client {
	hc := &http.Client{Timeout: timeout}
	if p := strings.TrimSpace(proxyRaw); p != "" {
		if pu, err := url.Parse(p); err == nil {
			hc.Transport = &http.Transport{Proxy: http.ProxyURL(pu)}
		}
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
