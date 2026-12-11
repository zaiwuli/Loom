package extract

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseMethodDictMBCoversRAR5AndPPMd(t *testing.T) {
	cases := []struct {
		method string
		want   int
	}{
		{"LZMA2:26", 64},
		{"LZMA2:128m", 128},
		{"RAR5:512m", 512},
		{"RAR5:1g", 1024},
		{"PPMd:o6:mem28", 256},
		{"PPMd:o8:mem512m", 512},
	}
	for _, tc := range cases {
		if got := ParseMethodDictMB(tc.method); got != tc.want {
			t.Fatalf("ParseMethodDictMB(%q) = %d, want %d", tc.method, got, tc.want)
		}
	}
}

func TestRangeReaderAtEnforcesPeekLimit(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-0/104857600")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("a"))
	}))
	defer ts.Close()

	ra, err := NewRangeReaderAt(context.Background(), ts.Client(), ts.URL, nil)
	if err != nil {
		t.Fatalf("NewRangeReaderAt failed: %v", err)
	}
	ra.maxTotalRead = 1024
	buf := make([]byte, 2048)
	if _, err := ra.ReadAt(buf, 0); err != ErrPeekLimitExceeded {
		t.Fatalf("expected ErrPeekLimitExceeded, got %v", err)
	}
}
