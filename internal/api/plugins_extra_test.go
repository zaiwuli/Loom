package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/zaiwuli/Loom/internal/storage"
)

func TestTelegramSealedBotTokenAndNoEcho(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st}

	// Seed legacy plaintext token -> loadTelegramConfig auto-seals and never echoes plaintext on GET.
	if err := st.SetJSON(context.Background(), "telegram_config", TelegramConfig{
		Enabled:  true,
		BotToken: "111111:LEGACY_PLAIN",
		ChatID:   "9988",
	}); err != nil {
		t.Fatalf("seed legacy: %v", err)
	}

	getRec := httptest.NewRecorder()
	srv.handleGetTelegram(getRec, httptest.NewRequest(http.MethodGet, "/api/v1/settings/telegram", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status=%d", getRec.Code)
	}
	var got TelegramConfig
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal GET: %v", err)
	}
	if got.BotToken != "" || got.BotTokenSealed != "" || !got.HasToken {
		t.Fatalf("expected write-only token (no echo) with HasToken=true, got %+v", got)
	}

	// Verify DB now stores sealed token without plaintext.
	var stored TelegramConfig
	_, _ = st.GetJSON(context.Background(), "telegram_config", &stored)
	if stored.BotToken != "" || stored.BotTokenSealed == "" || !stored.HasToken {
		t.Fatalf("expected auto-sealed token in DB, got %+v", stored)
	}

	// PUT new token seals it and never echoes it back in response.
	body, _ := json.Marshal(TelegramConfig{
		Enabled:  true,
		BotToken: "222222:NEW_SECRET_TOKEN",
		ChatID:   "9988",
	})
	putRec := httptest.NewRecorder()
	srv.handlePutTelegram(putRec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/telegram", bytes.NewReader(body)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	if bytes.Contains(putRec.Body.Bytes(), []byte("222222:NEW_SECRET_TOKEN")) {
		t.Fatalf("PUT response leaked plaintext BotToken: %s", putRec.Body.String())
	}

	_, plain := srv.loadTelegramConfig(context.Background())
	if plain != "222222:NEW_SECRET_TOKEN" {
		t.Fatalf("expected decrypted token 222222:NEW_SECRET_TOKEN, got %q", plain)
	}

	// PUT without BotToken preserves existing sealed token.
	keepBody, _ := json.Marshal(TelegramConfig{
		Enabled: true,
		ChatID:  "7777",
	})
	keepRec := httptest.NewRecorder()
	srv.handlePutTelegram(keepRec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/telegram", bytes.NewReader(keepBody)))
	if keepRec.Code != http.StatusOK {
		t.Fatalf("keep PUT status=%d", keepRec.Code)
	}
	cfgAfter, plainAfter := srv.loadTelegramConfig(context.Background())
	if cfgAfter.ChatID != "7777" || plainAfter != "222222:NEW_SECRET_TOKEN" {
		t.Fatalf("expected existing token preserved, got cfg=%+v plain=%q", cfgAfter, plainAfter)
	}

	// ClearToken removes the sealed token.
	clearBody, _ := json.Marshal(TelegramConfig{
		Enabled:    false,
		ChatID:     "7777",
		ClearToken: true,
	})
	clearRec := httptest.NewRecorder()
	srv.handlePutTelegram(clearRec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/telegram", bytes.NewReader(clearBody)))
	if clearRec.Code != http.StatusOK {
		t.Fatalf("clear PUT status=%d", clearRec.Code)
	}
	cfgCleared, plainCleared := srv.loadTelegramConfig(context.Background())
	if cfgCleared.HasToken || plainCleared != "" {
		t.Fatalf("expected cleared token, got cfg=%+v plain=%q", cfgCleared, plainCleared)
	}
}

func TestWebhookURLValidation(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st}

	putWebhook := func(rawURL string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(WebhookConfig{
			Enabled: true,
			Preset:  "wecom",
			URL:     rawURL,
		})
		rec := httptest.NewRecorder()
		srv.handlePutWebhook(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/webhook", bytes.NewReader(body)))
		return rec
	}

	// Full callback URL with query params (WeCom ?key=...) must be accepted.
	wecomURL := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=693axxx6-7aoc-4bc4-97a0-0ec2sifa5aaa"
	if rec := putWebhook(wecomURL); rec.Code != http.StatusOK {
		t.Fatalf("expected WeCom URL with query to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	// Embedded credentials, fragments, and loopback hosts must still be rejected.
	for _, bad := range []string{
		"https://user:pass@qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc#frag",
		"http://127.0.0.1:8080/hook?key=abc",
	} {
		if rec := putWebhook(bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected %q to be rejected with 400, got %d: %s", bad, rec.Code, rec.Body.String())
		}
	}

	// Base URLs (Telegram api_base) must still reject query params.
	tgBody, _ := json.Marshal(TelegramConfig{
		Enabled: true,
		APIBase: "https://tg-proxy.example.com?foo=bar",
	})
	tgRec := httptest.NewRecorder()
	srv.handlePutTelegram(tgRec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/telegram", bytes.NewReader(tgBody)))
	if tgRec.Code != http.StatusBadRequest {
		t.Fatalf("expected Telegram api_base with query to be rejected with 400, got %d: %s", tgRec.Code, tgRec.Body.String())
	}
}

func TestHandleTestTelegramSendsFormattedHTMLCard(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st}

	var gotPayload map[string]any
	var gotPath string
	mockTG := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer mockTG.Close()

	sealed, err := st.SealString("123456:TEST_TOKEN")
	if err != nil {
		t.Fatalf("seal token: %v", err)
	}
	if err := st.SetJSON(context.Background(), "telegram_config", TelegramConfig{
		Enabled:        true,
		BotTokenSealed: sealed,
		HasToken:       true,
		ChatID:         "998877",
		APIBase:        mockTG.URL,
	}); err != nil {
		t.Fatalf("seed telegram_config: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.handleTestTelegram(rec, httptest.NewRequest(http.MethodPost, "/api/v1/settings/telegram/test", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("handleTestTelegram status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotPath != "/bot123456:TEST_TOKEN/sendMessage" {
		t.Fatalf("unexpected Telegram endpoint path: %q", gotPath)
	}
	if gotPayload["chat_id"] != "998877" {
		t.Fatalf("unexpected chat_id: %+v", gotPayload)
	}
	if gotPayload["parse_mode"] != "HTML" {
		t.Fatalf("expected parse_mode=HTML, got %+v", gotPayload)
	}
	wantText := "🔔 <b>Loom 测试通知</b>\n\n✅ 连接状态：Telegram 机器人连接正常\n📝 说明：后续将按配置推送离线与解压任务状态"
	if gotPayload["text"] != wantText {
		t.Fatalf("unexpected test notification text:\ngot:  %q\nwant: %q", gotPayload["text"], wantText)
	}
}
