package links

import (
	"bytes"
	"testing"
)

func TestTorrentDeeplyNestedDictDoesNotOverflow(t *testing.T) {
	var buf bytes.Buffer
	const depth = 100
	for i := 0; i < depth; i++ {
		buf.WriteString("d1:a")
	}
	buf.WriteString("i1e")
	for i := 0; i < depth; i++ {
		buf.WriteByte('e')
	}
	if _, _, _, err := TorrentToMagnet(buf.Bytes()); err == nil {
		t.Fatalf("expected error for deeply nested bencode dict (depth=%d), got nil", depth)
	}
}

func TestTorrentBencodeLengthOverflowDoesNotPanic(t *testing.T) {
	if _, _, _, err := TorrentToMagnet([]byte("d9223372036854775807:e")); err == nil {
		t.Fatalf("expected error for huge bencode string length, got nil")
	}
}
