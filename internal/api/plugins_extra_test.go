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

func TestNormalizeFoldingConfig(t *testing.T) {
	// Legacy single parent_cid migrates into targets.
	legacy := normalizeFoldingConfig(FoldingConfig{
		Enabled:    true,
		ParentCID:  "1001",
		ParentName: "解压输出",
	})
	if legacy.KeepDays != 7 || legacy.ArchiveTitle != "历史归档" {
		t.Fatalf("unexpected defaults: %+v", legacy)
	}
	if len(legacy.Targets) != 1 || legacy.Targets[0].CID != "1001" || legacy.Targets[0].Name != "解压输出" {
		t.Fatalf("expected legacy migration, got %+v", legacy.Targets)
	}

	// Multi-directory deduplication preserves order and syncs ParentCID to first target.
	multi := normalizeFoldingConfig(FoldingConfig{
		Enabled:  true,
		KeepDays: 14,
		Targets: []FoldingTarget{
			{CID: "1001", Name: "解压输出"},
			{CID: "2002", Name: "离线下载"},
			{CID: "1001", Name: "重复项"},
			{CID: "   ", Name: "空项"},
		},
	})
	if len(multi.Targets) != 2 || multi.Targets[0].CID != "1001" || multi.Targets[1].CID != "2002" {
		t.Fatalf("unexpected multi targets: %+v", multi.Targets)
	}
	if multi.ParentCID != "1001" || multi.ParentName != "解压输出" {
		t.Fatalf("unexpected synced parent: %s / %s", multi.ParentCID, multi.ParentName)
	}
}

func TestTelegramPlainBotTokenAndLegacyMigration(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st}

	// Legacy sealed token is decrypted transparently on GET.
	sealed, err := st.SealString("111111:LEGACY_SECRET")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if err := st.SetJSON(context.Background(), "telegram_config", TelegramConfig{
		Enabled:        true,
		BotTokenSealed: sealed,
		ChatID:         "9988",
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
	if got.BotToken != "111111:LEGACY_SECRET" || !got.HasToken || got.BotTokenSealed != "" {
		t.Fatalf("unexpected legacy GET result: %+v", got)
	}

	// PUT stores plaintext BotToken without BotTokenSealed.
	body, _ := json.Marshal(TelegramConfig{
		Enabled:  true,
		BotToken: "222222:PLAIN_TOKEN",
		ChatID:   "9988",
	})
	putRec := httptest.NewRecorder()
	srv.handlePutTelegram(putRec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/telegram", bytes.NewReader(body)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	var stored TelegramConfig
	_, _ = st.GetJSON(context.Background(), "telegram_config", &stored)
	if stored.BotToken != "222222:PLAIN_TOKEN" || stored.BotTokenSealed != "" || !stored.HasToken {
		t.Fatalf("expected plaintext storage, got %+v", stored)
	}
}
