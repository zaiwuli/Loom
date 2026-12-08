package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/storage"
)

func TestAPITokenMiddlewareSameOriginUI(t *testing.T) {
	dataDir := t.TempDir()
	st, err := storage.Open(filepath.Join(dataDir, "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sum := sha256.Sum256([]byte("secret-token"))
	if err := st.SetJSON(context.Background(), "api_tokens", []APITokenRecord{
		{ID: "t1", Name: "test", Hash: hex.EncodeToString(sum[:])},
	}); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(config.Config{DataDir: dataDir, DBPath: filepath.Join(dataDir, "loom.db")}, st, events.NewBus(), fstest.MapFS{"index.html": {Data: []byte("ok")}})
	h := srv.Handler()

	cases := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"external without token", nil, http.StatusUnauthorized},
		{"external with valid bearer", map[string]string{"Authorization": "Bearer secret-token"}, http.StatusOK},
		{"browser Sec-Fetch-Site same-origin without Referer", map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusOK},
		{"HTTP LAN Referer without Sec-Fetch-Site", map[string]string{"Referer": "http://192.168.1.10:5656/"}, http.StatusOK},
		{"cross-site Sec-Fetch-Site blocked even with Referer", map[string]string{"Sec-Fetch-Site": "cross-site", "Referer": "http://192.168.1.10:5656/"}, http.StatusUnauthorized},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:5656/api/v1/plugins", nil)
		req.Host = "192.168.1.10:5656"
		for k, v := range tc.headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: want %d, got %d (%s)", tc.name, tc.want, rec.Code, rec.Body.String())
		}
	}
}

func TestAPITokenCacheInvalidationOnCreateAndDelete(t *testing.T) {
	dataDir := t.TempDir()
	st, err := storage.Open(filepath.Join(dataDir, "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := NewServer(config.Config{DataDir: dataDir, DBPath: filepath.Join(dataDir, "loom.db")}, st, events.NewBus(), fstest.MapFS{"index.html": {Data: []byte("ok")}})
	h := srv.Handler()

	// Initially no tokens -> external request allowed (and empty token slice cached).
	req := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:5656/api/v1/plugins", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 without tokens, got %d", rec.Code)
	}

	// Create a token via API -> cache must invalidate immediately.
	createReq := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:5656/api/v1/settings/tokens", bytes.NewReader([]byte(`{"name":"ios"}`)))
	createReq.Header.Set("Sec-Fetch-Site", "same-origin")
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create token failed: %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Token  string         `json:"token"`
		Record APITokenRecord `json:"record"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil || created.Token == "" {
		t.Fatalf("decode create token: %v", err)
	}

	// External request without token must now be rejected.
	req2 := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:5656/api/v1/plugins", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after token created, got %d", rec2.Code)
	}

	// Delete token via API -> cache invalidates and external request is allowed again.
	delReq := httptest.NewRequest(http.MethodDelete, "http://192.168.1.10:5656/api/v1/settings/tokens/"+created.Record.ID, nil)
	delReq.Header.Set("Sec-Fetch-Site", "same-origin")
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete token failed: %d %s", delRec.Code, delRec.Body.String())
	}

	req3 := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:5656/api/v1/plugins", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 after token deleted, got %d", rec3.Code)
	}
}
