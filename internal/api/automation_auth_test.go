package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
