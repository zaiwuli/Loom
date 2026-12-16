package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zaiwuli/Loom/internal/plugins"
	"github.com/zaiwuli/Loom/internal/storage"
)

func newOfflineTestTask(hash, targetCID, status string) storage.Task {
	return storage.Task{
		Kind:      "magnet",
		SourceURI: "magnet:?xt=urn:btih:" + hash,
		Identity:  hash,
		Title:     "Task-" + hash[:6],
		Status:    status,
		Stage:     "offline_submit",
		Detail:    "seeded",
		TargetCID: targetCID,
	}
}

func TestUnpackPasswordsPlaintextRoundTripAppendDeleteClearAndSealedAtRest(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	h := srv.Handler()
	ctx := context.Background()

	// 1. Fresh GET returns empty slice (never null) and consistent flags.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/settings/unpack", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("initial GET unpack failed: %d %s", rec.Code, rec.Body.String())
	}
	var got UnpackConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal initial unpack: %v", err)
	}
	if got.Passwords == nil || len(got.Passwords) != 0 || got.HasPasswords || got.PasswordCount != 0 {
		t.Fatalf("expected empty plaintext passwords array on fresh config, got %+v", got)
	}

	// 2. PUT initial passwords (with whitespace + duplicate) -> returns trimmed deduped plaintext, stores encrypted at rest.
	putUnpack := func(payload map[string]any) UnpackConfig {
		t.Helper()
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/unpack", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("PUT unpack failed: %d %s", w.Code, w.Body.String())
		}
		var resp struct {
			OK     bool         `json:"ok"`
			Unpack UnpackConfig `json:"unpack"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal PUT unpack response: %v", err)
		}
		if resp.Unpack.PasswordsSealed != "" {
			t.Fatalf("API must never expose passwords_sealed ciphertext")
		}
		return resp.Unpack
	}

	u1 := putUnpack(map[string]any{
		"passwords": []string{" alpha123 ", "beta456", "alpha123", ""},
	})
	if len(u1.Passwords) != 2 || u1.Passwords[0] != "alpha123" || u1.Passwords[1] != "beta456" {
		t.Fatalf("unexpected PUT passwords response: %+v", u1)
	}
	if !u1.HasPasswords || u1.PasswordCount != 2 {
		t.Fatalf("expected has_passwords=true password_count=2, got %+v", u1)
	}

	// Verify SQLite storage has sealed ciphertext and NO plaintext password strings.
	var rawKV map[string]any
	ok, err := srv.store.GetJSON(ctx, "unpack_config", &rawKV)
	if err != nil || !ok {
		t.Fatalf("read raw unpack_config: ok=%v err=%v", ok, err)
	}
	rawBytes, _ := json.Marshal(rawKV)
	rawStr := string(rawBytes)
	if strings.Contains(rawStr, "alpha123") || strings.Contains(rawStr, "beta456") {
		t.Fatalf("stored unpack_config must encrypt passwords at rest, found plaintext in %s", rawStr)
	}
	if sealed, _ := rawKV["passwords_sealed"].(string); sealed == "" {
		t.Fatalf("expected passwords_sealed to be populated in storage: %s", rawStr)
	}

	// 3. Subsequent GET returns decrypted plaintext passwords.
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/v1/settings/unpack", nil))
	var got2 UnpackConfig
	if err := json.Unmarshal(recGet.Body.Bytes(), &got2); err != nil {
		t.Fatalf("decode GET unpack: %v", err)
	}
	if len(got2.Passwords) != 2 || got2.Passwords[0] != "alpha123" || got2.Passwords[1] != "beta456" || !got2.HasPasswords || got2.PasswordCount != 2 {
		t.Fatalf("expected GET unpack to echo plaintext passwords, got %+v", got2)
	}

	// 4. Updating other policy fields WITHOUT passing passwords preserves existing passwords.
	uPolicy := putUnpack(map[string]any{
		"output_date_dir": false,
		"original_action": "keep",
	})
	if len(uPolicy.Passwords) != 2 || uPolicy.Passwords[0] != "alpha123" || uPolicy.Passwords[1] != "beta456" {
		t.Fatalf("policy-only save must preserve existing passwords, got %+v", uPolicy)
	}
	if uPolicy.OutputDateDir == nil || *uPolicy.OutputDateDir || uPolicy.OriginalAction != "keep" {
		t.Fatalf("policy fields did not persist: %+v", uPolicy)
	}

	// 5. Append a third password & remove one password.
	uAppended := putUnpack(map[string]any{
		"passwords": []string{"alpha123", "beta456", "gamma789"},
	})
	if len(uAppended.Passwords) != 3 || uAppended.Passwords[2] != "gamma789" || uAppended.PasswordCount != 3 {
		t.Fatalf("append failed: %+v", uAppended)
	}

	uDeletedOne := putUnpack(map[string]any{
		"passwords": []string{"alpha123", "gamma789"},
	})
	if len(uDeletedOne.Passwords) != 2 || uDeletedOne.Passwords[0] != "alpha123" || uDeletedOne.Passwords[1] != "gamma789" || uDeletedOne.PasswordCount != 2 {
		t.Fatalf("single delete failed: %+v", uDeletedOne)
	}

	// 6. Clear via clear_passwords=true.
	uCleared := putUnpack(map[string]any{
		"clear_passwords": true,
	})
	if uCleared.Passwords == nil || len(uCleared.Passwords) != 0 || uCleared.HasPasswords || uCleared.PasswordCount != 0 {
		t.Fatalf("clear_passwords failed: %+v", uCleared)
	}

	// 7. Re-seed and clear via explicit empty array passwords=[].
	_ = putUnpack(map[string]any{"passwords": []string{"temp1"}})
	uEmpty := putUnpack(map[string]any{"passwords": []string{}})
	if uEmpty.Passwords == nil || len(uEmpty.Passwords) != 0 || uEmpty.HasPasswords || uEmpty.PasswordCount != 0 {
		t.Fatalf("explicit empty array clear failed: %+v", uEmpty)
	}
}

func TestOfflineDateDirConfigDefaultsAndRoundTrip(t *testing.T) {
	media := t.TempDir()
	work := t.TempDir()
	srv := newTestServer(t, media, work)
	h := srv.Handler()

	// Default is true on both /api/v1/settings/p115 and /api/v1/settings/paths.
	r1 := httptest.NewRecorder()
	h.ServeHTTP(r1, httptest.NewRequest(http.MethodGet, "/api/v1/settings/p115", nil))
	var p115Resp map[string]any
	if err := json.Unmarshal(r1.Body.Bytes(), &p115Resp); err != nil {
		t.Fatal(err)
	}
	if p115Resp["offline_date_dir"] != true {
		t.Fatalf("expected default offline_date_dir=true on GET /settings/p115, got %+v", p115Resp)
	}

	r2 := httptest.NewRecorder()
	h.ServeHTTP(r2, httptest.NewRequest(http.MethodGet, "/api/v1/settings/paths", nil))
	var pathsResp PathsCenterPayload
	if err := json.Unmarshal(r2.Body.Bytes(), &pathsResp); err != nil {
		t.Fatal(err)
	}
	if pathsResp.P115.OfflineDateDir == nil || !*pathsResp.P115.OfflineDateDir {
		t.Fatalf("expected default offline_date_dir=true on GET /settings/paths, got %+v", pathsResp.P115)
	}

	// Toggle off via /api/v1/settings/paths.
	payload := map[string]any{
		"p115": map[string]any{
			"cloud_root_cid":   "10",
			"offline_cid":      "100",
			"offline_date_dir": false,
		},
		"unpack": map[string]any{},
		"local": map[string]any{
			"media_root":        media,
			"work_dir":          work,
			"min_free_space_gb": 5,
		},
		"sources": []any{},
	}
	raw, _ := json.Marshal(payload)
	r3 := httptest.NewRecorder()
	h.ServeHTTP(r3, httptest.NewRequest(http.MethodPut, "/api/v1/settings/paths", bytes.NewReader(raw)))
	if r3.Code != http.StatusOK {
		t.Fatalf("PUT paths failed: %d %s", r3.Code, r3.Body.String())
	}

	// Cookie-only PUT /api/v1/settings/p115 must preserve offline_date_dir=false.
	r4 := httptest.NewRecorder()
	h.ServeHTTP(r4, httptest.NewRequest(http.MethodPut, "/api/v1/settings/p115", strings.NewReader(`{"cookie":"UID=1_A1_1; CID=a; SEID=b"}`)))
	if r4.Code != http.StatusOK {
		t.Fatalf("PUT p115 failed: %d %s", r4.Code, r4.Body.String())
	}
	if srv.offlineDateDirEnabled() {
		t.Fatalf("expected cookie-only update to preserve offline_date_dir=false")
	}
}

func TestPasswordsPluginCatalogMentionsPlaintextNotWriteOnly(t *testing.T) {
	for _, pl := range plugins.Catalog() {
		if pl.ID == "passwords" {
			if strings.Contains(pl.Desc, "只写不读") {
				t.Fatalf("passwords plugin description must not say 只写不读, got %q", pl.Desc)
			}
			return
		}
	}
	t.Fatal("passwords plugin not found in catalog")
}
