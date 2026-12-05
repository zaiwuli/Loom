package archive

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const DefaultMaxFilenameBytes = 200

var (
	illegalFSCharsRe = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)
	tailAnchorRe     = regexp.MustCompile(`(?i)(\s*(?:[-_]\s*)?(?:S\d{1,2}E\d{1,3}|EP?\d{1,3}|Part\s*\d+|CD\d+|#\d+|\(\d{4}\)|\[\d{4}\]|\d{4}p|4K))$`)
)

// SanitizeFilename removes filesystem-illegal characters (Windows/SMB/115) and trims trailing dots/spaces.
func SanitizeFilename(name string) string {
	s := strings.TrimSpace(illegalFSCharsRe.ReplaceAllString(name, " "))
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimRight(s, ". ")
	return s
}

// SafeTruncateFilename truncates a filename strictly on UTF-8 rune boundaries so its byte length
// never exceeds maxBytes (default 200), preserving the extension and trailing episode/year anchor.
func SafeTruncateFilename(name string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFilenameBytes
	}
	clean := SanitizeFilename(name)
	if len(clean) <= maxBytes {
		return clean
	}

	ext := filepath.Ext(clean)
	if len(ext) > 16 || strings.ContainsAny(ext, " ") {
		ext = ""
	}
	stem := strings.TrimSuffix(clean, ext)

	anchor := ""
	if m := tailAnchorRe.FindStringSubmatch(stem); len(m) > 1 {
		candidate := m[1]
		if len(candidate)+len(ext)+12 <= maxBytes {
			anchor = candidate
			stem = strings.TrimSpace(strings.TrimSuffix(stem, candidate))
		}
	}

	ellipsis := "…"
	budget := maxBytes - len(ext) - len(anchor) - len(ellipsis)
	if budget > 0 {
		head := strings.TrimRight(truncateUTF8Bytes(stem, budget), " .-_")
		if head != "" {
			return head + ellipsis + anchor + ext
		}
	}

	// Fallback without anchor/ellipsis, guarding against empty stem (e.g. ".mp4").
	if maxBytes > len(ext) {
		head := strings.TrimRight(truncateUTF8Bytes(stem, maxBytes-len(ext)), " .-_")
		if head != "" {
			return head + ext
		}
	}
	return truncateUTF8Bytes(clean, maxBytes)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > maxBytes {
			break
		}
		n = i + size
	}
	return s[:n]
}
