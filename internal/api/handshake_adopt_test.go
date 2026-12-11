package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestHandshakeAdoptsFirstSecret verifies one-click pairing from the Sorter
// side when Loom has no secret configured yet: the first handshake is
// accepted and adopts the presented secret, after which link endpoints are
// fail-closed with that secret.
func TestHandshakeAdoptsFirstSecret(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body, _ := json.Marshal(map[string]any{
		"sorter_url": "http://sorter.example:5657",
		"secret":     "first-pair-code",
		"version":    "1.0.0",
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/link/handshake", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Link-Secret", "first-pair-code")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected first handshake adopted, got HTTP %d", resp.StatusCode)
	}

	// Without the adopted secret, tasks endpoint stays fail-closed.
	resp2, err := http.Get(ts.URL + "/api/v1/link/tasks")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without adopted secret, got %d", resp2.StatusCode)
	}

	req3, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/link/tasks", nil)
	req3.Header.Set("X-Link-Secret", "first-pair-code")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with adopted secret, got %d", resp3.StatusCode)
	}
}
