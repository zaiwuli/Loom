package ocr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientDisabled(t *testing.T) {
	c := NewClient("", nil)
	if c.Enabled() {
		t.Fatalf("expected disabled client")
	}
	if _, err := c.Health(context.Background()); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}
}

func TestClientHealthAndRecognize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(HealthStatus{OK: true, Service: "loom-ocr", ModelLoaded: false})
		case "/ocr":
			if _, _, err := r.FormFile("file"); err != nil {
				http.Error(w, "missing file", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(Result{OK: true, Lines: []string{"密码: 8888"}, Text: "密码: 8888"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, srv.Client())
	st, err := c.Health(context.Background())
	if err != nil || !st.OK {
		t.Fatalf("health failed: %+v, %v", st, err)
	}
	res, err := c.Recognize(context.Background(), "hint.png", []byte("png-bytes"))
	if err != nil || !res.OK || res.Text != "密码: 8888" {
		t.Fatalf("recognize failed: %+v, %v", res, err)
	}
}
