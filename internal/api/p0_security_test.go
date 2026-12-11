package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zaiwuli/Loom/internal/p115"
)

func TestP0SecurityHardening(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	h := srv.Handler()

	// 1. Sorter link handshake must be Fail-Closed when no secret is configured.
	hsRec := httptest.NewRecorder()
	h.ServeHTTP(hsRec, httptest.NewRequest(http.MethodPost, "/api/v1/link/handshake", strings.NewReader(`{"sorter_url":"http://192.168.1.50:5657"}`)))
	if hsRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 fail-closed on /api/v1/link/handshake without secret, got %d", hsRec.Code)
	}

	// Configure a secret and verify query ?secret= is rejected while X-Link-Secret header succeeds.
	sealed, _ := srv.store.SealString("s3cr3t")
	_ = srv.saveSorterLinkConfig(context.Background(), SorterLinkConfig{Enabled: true, SecretSealed: sealed})

	qRec := httptest.NewRecorder()
	h.ServeHTTP(qRec, httptest.NewRequest(http.MethodGet, "/api/v1/link/tasks?secret=s3cr3t", nil))
	if qRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for query ?secret=, got %d", qRec.Code)
	}
	hdrReq := httptest.NewRequest(http.MethodGet, "/api/v1/link/tasks", nil)
	hdrReq.Header.Set("X-Link-Secret", "s3cr3t")
	hdrRec := httptest.NewRecorder()
	h.ServeHTTP(hdrRec, hdrReq)
	if hdrRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for X-Link-Secret header, got %d", hdrRec.Code)
	}

	// 2. Pair with loopback / metadata URL must be rejected (SSRF guard).
	for _, badURL := range []string{"http://127.0.0.1:5657", "http://169.254.169.254/latest"} {
		body, _ := json.Marshal(map[string]any{"sorter_url": badURL, "secret": "s3cr3t"})
		pReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings/sorter-link/pair", bytes.NewReader(body))
		pReq.Header.Set("Content-Type", "application/json")
		pRec := httptest.NewRecorder()
		h.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 SSRF block for %s, got %d (%s)", badURL, pRec.Code, pRec.Body.String())
		}
	}

	// 3. CSRF simple-request content types rejected on state-changing API routes.
	csrfReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/magnet", strings.NewReader("text=magnet:?xt=urn:btih:123"))
	csrfReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for form-urlencoded CSRF, got %d", csrfRec.Code)
	}

	// 4. Changing Telegram api_base without supplying a new bot_token must clear stored token.
	putTG := func(payload map[string]any) TelegramConfig {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/telegram", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT telegram failed: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Config TelegramConfig `json:"config"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Config
	}
	c1 := putTG(map[string]any{"enabled": true, "bot_token": "123:ABC", "chat_id": "99", "api_base": "https://api.telegram.org"})
	if !c1.HasToken {
		t.Fatalf("expected HasToken=true after initial save")
	}
	c2 := putTG(map[string]any{"enabled": true, "chat_id": "99", "api_base": "https://evil.example.com"})
	if c2.HasToken {
		t.Fatalf("expected HasToken=false after api_base changed without new token")
	}
}

func TestCloudExtractTimeoutRequeuesInsteadOfZombieAndSquashGuards(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	// 1. DeadlineExceeded during submission must requeue, never leave task stuck in running.
	srv.cloudExtractSubmitter = func(_ context.Context, _ cloudExtractParams) (cloudExtractSubmitResult, error) {
		return cloudExtractSubmitResult{}, context.DeadlineExceeded
	}
	enq, err := srv.enqueueCloudExtract(ctx, cloudExtractParams{Pickcode: "pc-timeout", FileName: "slow.zip", Trigger: "bark"})
	if err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	srv.processCloudExtractQueueOnce(ctx)
	gotTask, _ := srv.store.GetTask(ctx, enq.TaskID)
	if gotTask.Status == "running" {
		t.Fatalf("task must not remain stuck in running after timeout: %+v", gotTask)
	}

	// 2. Squash name collision: inner file has same name as outer shell -> outer shell renamed before BatchMove.
	ops := &fakeCloudDirOps{
		dirs: map[string][]p115.CloudFile{
			"root-col":  {{FID: "shell-col", Name: "album", IsDir: true}},
			"shell-col": {{FID: "inner-1", Name: "album", IsDir: true}, {FID: "inner-2", Name: "a.mp4", IsDir: false}},
		},
	}
	moved, err := srv.squashCloudExtractRootWithOps(ctx, ops, "root-col", "collision.zip")
	if err != nil || moved != 2 {
		t.Fatalf("expected 2 moved with rename guard, got moved=%d err=%v", moved, err)
	}
	if ops.renamedFID != "shell-col" || !strings.HasPrefix(ops.renamedTo, ".loom_shell_") {
		t.Fatalf("expected outer shell renamed before move, got fid=%s name=%s", ops.renamedFID, ops.renamedTo)
	}
}
