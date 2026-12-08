package archive

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	reEmailProtected   = regexp.MustCompile(`(?i)(?:\[email[\s\xa0]+protected\]@*)+`)
	reHashCreatorTag   = regexp.MustCompile(`#([^\s_#\\/:*?"<>|]{2,24})`)
	reTrailingPartTag  = regexp.MustCompile(`(?i)(?:\s*[\(（]\d{1,3}[\)）]|[_\-\s]+(?:0?\d{1,3}|p\d{1,2}|part\s*\d{1,2}|ep\d{1,2}|cd\d{1,2}|上|中|下))+$`)
	reTelegramIDSeries = regexp.MustCompile(`^(?:5_\d{6,}|\d{5,})$`)
	reSeriesNoiseTail  = regexp.MustCompile(`(?:[_\-\s]+(?:来源方式|资源日期|完整版|高清版|无水印|合集|VIP|SVIP).*)$`)
	reValidFileExt     = regexp.MustCompile(`^\.[a-zA-Z0-9]{1,6}$`)
)

var genericSeriesBlacklist = map[string]bool{
	"完整版": true, "高清版": true, "无水印": true, "合集": true,
	"视频": true, "图片": true, "未命名": true, "原档": true,
	"video": true, "movie": true, "new": true, "test": true,
}

// SafeFileExt returns the lowercase extension only if it looks like a real extension (1-6 ASCII alnum chars),
// avoiding mistaking domain dots like "www.98T.la@title" for file extensions.
func SafeFileExt(name string) string {
	ext := filepath.Ext(strings.TrimSpace(name))
	if reValidFileExt.MatchString(ext) {
		return strings.ToLower(ext)
	}
	return ""
}

// ExtractSeriesKey derives a normalized grouping key (lowercase) and a clean folder name
// for clustering loose files that share the same base title into a dedicated folder.
// Returns ("", "") if the filename is meaningless, too short, or a generic/ID token.
func ExtractSeriesKey(rawName string, stripPrefixes []string) (string, string) {
	stem := strings.TrimSpace(rawName)
	if ext := SafeFileExt(stem); ext != "" {
		stem = strings.TrimSuffix(stem, filepath.Ext(stem))
	}

	// 1. Strip [email protected]@ and URL prefixes iteratively.
	for i := 0; i < 4; i++ {
		next := reEmailProtected.ReplaceAllString(stem, "")
		next = reURLPrefix.ReplaceAllString(strings.TrimSpace(next), "")
		next = strings.TrimSpace(next)
		if next == stem {
			break
		}
		stem = next
	}

	// 2. Strip emojis and configured marketing prefixes.
	stem = stripEmojiAndDecor(stem)
	for _, p := range stripPrefixes {
		p = strings.TrimSpace(p)
		if p != "" {
			stem = strings.ReplaceAll(stem, p, "")
		}
	}

	// 3. Strip embedded dates + timestamps without eating adjacent chars.
	stem = reFullDateDashStrip.ReplaceAllString(stem, " ")
	stem = stripPreservingBoundary(stem, reFullDate8Strip)
	stem = reYearMonth.ReplaceAllString(stem, " ")
	stem = stripPreservingBoundary(stem, reYearOnly)

	// 4. Strip trailing part/episode/collection indices: (1), _02, -5, -031, Part1, etc.
	stem = strings.Trim(stem, " _-.,·~")
	stem = reTrailingPartTag.ReplaceAllString(stem, "")
	stem = reIllegalWinChar.ReplaceAllString(stem, " ")
	stem = reMultiUnderscore.ReplaceAllString(stem, "_")
	stem = reMultiSpace.ReplaceAllString(stem, " ")
	stem = strings.Trim(stem, " _-.,·~")

	if stem == "" {
		return "", ""
	}

	// Prefer explicit #CreatorName tag for very long marketing titles (e.g. 重磅_原创大神_#石先生_...).
	folderName := stem
	if utf8.RuneCountInString(folderName) > 28 {
		if m := reHashCreatorTag.FindStringSubmatch(folderName); len(m) == 2 {
			folderName = strings.TrimSpace(m[1])
		} else {
			folderName = strings.Trim(reSeriesNoiseTail.ReplaceAllString(folderName, ""), " _-.,·~")
		}
	}
	folderName = strings.Trim(folderName, " _-.,·~【】[]")
	folderName = SafeTruncateFilename(folderName, 60)

	// Guardrails against meaningless / pure-number / Telegram ID / generic keys.
	if utf8.RuneCountInString(folderName) < 2 {
		return "", ""
	}
	lower := strings.ToLower(folderName)
	if genericSeriesBlacklist[lower] || reMeaningless.MatchString(folderName) || reTelegramIDSeries.MatchString(folderName) {
		return "", ""
	}
	// Reject keys made solely of digits & punctuation.
	hasLetterOrHan := false
	for _, r := range folderName {
		if unicode.IsLetter(r) || unicode.Is(unicode.Han, r) {
			hasLetterOrHan = true
			break
		}
	}
	if !hasLetterOrHan {
		return "", ""
	}
	return lower, folderName
}
