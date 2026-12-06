package links

import (
	"strings"
	"testing"
)

func TestTorrentToMagnet(t *testing.T) {
	// Minimal valid bencoded torrent: d8:announce4:test4:infod6:lengthi1234e4:name10:sample.mkv12:piece lengthi16384e6:pieces20:01234567890123456789ee
	raw := []byte("d8:announce4:test4:infod6:lengthi1234e4:name10:sample.mkv12:piece lengthi16384e6:pieces20:01234567890123456789ee")
	mag, name, hash, err := TorrentToMagnet(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "sample.mkv" {
		t.Fatalf("expected name sample.mkv, got %q", name)
	}
	if len(hash) != 40 {
		t.Fatalf("expected 40-char SHA1 hex, got %q", hash)
	}
	if !strings.HasPrefix(mag, "magnet:?xt=urn:btih:"+hash) || !strings.Contains(mag, "dn=sample.mkv") {
		t.Fatalf("unexpected magnet: %s", mag)
	}
}

func TestTorrentToMagnetInvalid(t *testing.T) {
	if _, _, _, err := TorrentToMagnet([]byte("not a torrent")); err == nil {
		t.Fatal("expected error for invalid torrent")
	}
}

func TestTorrentBencodeDepthLimit(t *testing.T) {
	deep := make([]byte, 0, 400)
	for i := 0; i < 150; i++ {
		deep = append(deep, 'l')
	}
	for i := 0; i < 150; i++ {
		deep = append(deep, 'e')
	}
	if _, _, _, err := TorrentToMagnet(deep); err == nil {
		t.Fatal("expected error for deeply nested bencode, got nil")
	}
}
