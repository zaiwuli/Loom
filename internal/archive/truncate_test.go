package archive

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSafeTruncateFilenamePreservesUTF8AndAnchor(t *testing.T) {
	longTitle := strings.Repeat("超长中文媒体标题测试", 15) // 450 bytes in UTF-8
	raw := longTitle + " - S01E08.mkv"

	got := SafeTruncateFilename(raw, 200)
	if !utf8.ValidString(got) {
		t.Fatalf("result is not valid UTF-8: %q", got)
	}
	if len(got) > 200 {
		t.Fatalf("expected <= 200 bytes, got %d bytes: %q", len(got), got)
	}
	if !strings.HasSuffix(got, " - S01E08.mkv") {
		t.Fatalf("expected episode anchor and extension preserved, got %q", got)
	}
}

func TestSanitizeFilenameRemovesIllegalChars(t *testing.T) {
	got := SanitizeFilename(`2025:08/01*示例?文件<名>|测试.mp4. `)
	if strings.ContainsAny(got, `\/:*?"<>|`) {
		t.Fatalf("illegal chars remained: %q", got)
	}
	if strings.HasSuffix(got, ".") || strings.HasSuffix(got, " ") {
		t.Fatalf("trailing dot/space remained: %q", got)
	}
}
