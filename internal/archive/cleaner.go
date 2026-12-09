package archive

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type ExtractedDate struct {
	Year  int
	Month int
	Day   int
}

func (d ExtractedDate) HasYear() bool  { return d.Year >= 1990 && d.Year <= 2099 }
func (d ExtractedDate) HasMonth() bool { return d.Month >= 1 && d.Month <= 12 }
func (d ExtractedDate) HasDay() bool   { return d.Day >= 1 && d.Day <= 31 }

func (d ExtractedDate) YearMonth() string {
	if !d.HasYear() || !d.HasMonth() {
		return ""
	}
	return fmt.Sprintf("%04d-%02d", d.Year, d.Month)
}

func (d ExtractedDate) PrefixString() string {
	if d.HasYear() && d.HasMonth() && d.HasDay() {
		return fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day)
	}
	if d.HasYear() && d.HasMonth() {
		return fmt.Sprintf("%04d-%02d", d.Year, d.Month)
	}
	if d.HasYear() {
		return fmt.Sprintf("%04d", d.Year)
	}
	if d.HasMonth() && d.HasDay() {
		return fmt.Sprintf("%02d-%02d", d.Month, d.Day)
	}
	return ""
}

var (
	reURLPrefix      = regexp.MustCompile(`(?i)^(?:\[email[\s\xa0]+protected\]@*\s*|\[[^\]]*url[^\]]*\]\s*|https?://[^\s/]+[/\s@_-]*|(?:www\.)?[a-z0-9][a-z0-9.-]*\.(?:com|net|org|la|cc|tv|me|vip|xyz|top|info|club|cn)(?:[@_\-\s\[]+|$))`)
	reBracketToday   = regexp.MustCompile(`[【\[]\s*今日\s*\d{1,2}\s*[-./月]\s*\d{1,2}\s*日?\s*[】\]]`)
	reTextToday      = regexp.MustCompile(`今日\s*\d{1,2}\s*月\s*\d{1,2}\s*日`)
	reFullDateDash       = regexp.MustCompile(`(20\d{2}|19\d{2})[-./年](\d{1,2})[-./月](\d{1,2})日?`)
	reFullDateDashStrip  = regexp.MustCompile(`(20\d{2}|19\d{2})[-./年](\d{1,2})[-./月](\d{1,2})日?(?:[_\-\sT]?(?:[01]\d|2[0-3])[-:]?[0-5]\d[-:]?[0-5]\d)?`)
	reFullDate8          = regexp.MustCompile(`(^|[^0-9])(20\d{2})(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])([^0-9]|$)`)
	reFullDate8Strip     = regexp.MustCompile(`(^|[^0-9])(20\d{2})(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])(?:[_\-\sT]?(?:[01]\d|2[0-3])[-:]?[0-5]\d[-:]?[0-5]\d)?([^0-9]|$)`)
	reYearMonth          = regexp.MustCompile(`(20\d{2}|19\d{2})[-./年](\d{1,2})月?`)
	reYearOnly           = regexp.MustCompile(`(^|[^0-9])(20\d{2}|19\d{2})(?:年)?([^0-9]|$)`)
	reMonthDay           = regexp.MustCompile(`(?:^|[^0-9])(\d{1,2})[-./月](\d{1,2})日?(?:[^0-9]|$)`)
	reTrailingIndex      = regexp.MustCompile(`(?:\s*[\(（]\d{1,3}[\)）])$`)
	reMultiUnderscore    = regexp.MustCompile(`_{2,}`)
	reMeaningless    = regexp.MustCompile(`(?i)^(?:img[_\-]?\d+|mp4[_\-]?\d+|vid[_\-]?\d+|v\d+|p\d+|\d{1,12}|video|movie|new)$`)
	reIllegalWinChar = regexp.MustCompile(`[\\/:*?"<>|]+`)
	reMultiSpace     = regexp.MustCompile(`\s{2,}`)
	reBatchPrefix    = regexp.MustCompile(`(?i)^(?:5_\d{8}|\d{6,}_|img_|mp4_|v\d{2,}|0\d{2}$)`)
)

// ExtractDate extracts date from a file or folder name (never from outer shell path).
func ExtractDate(name string) ExtractedDate {
	if m := reFullDateDash.FindStringSubmatch(name); len(m) == 4 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		if validYMD(y, mo, d) {
			return ExtractedDate{Year: y, Month: mo, Day: d}
		}
	}
	if m := reFullDate8.FindStringSubmatch(name); len(m) == 6 {
		y, _ := strconv.Atoi(m[2])
		mo, _ := strconv.Atoi(m[3])
		d, _ := strconv.Atoi(m[4])
		if validYMD(y, mo, d) {
			return ExtractedDate{Year: y, Month: mo, Day: d}
		}
	}
	if m := reYearMonth.FindStringSubmatch(name); len(m) == 3 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if y >= 1990 && y <= 2099 && mo >= 1 && mo <= 12 {
			return ExtractedDate{Year: y, Month: mo}
		}
	}
	if m := reYearOnly.FindStringSubmatch(name); len(m) == 4 {
		y, _ := strconv.Atoi(m[2])
		if y >= 1990 && y <= 2099 {
			return ExtractedDate{Year: y}
		}
	}
	if m := reMonthDay.FindStringSubmatch(name); len(m) == 3 {
		mo, _ := strconv.Atoi(m[1])
		d, _ := strconv.Atoi(m[2])
		if mo >= 1 && mo <= 12 && d >= 1 && d <= 31 {
			return ExtractedDate{Month: mo, Day: d}
		}
	}
	return ExtractedDate{}
}

func validYMD(y, m, d int) bool {
	return y >= 1990 && y <= 2099 && m >= 1 && m <= 12 && d >= 1 && d <= 31
}

// CleanName normalizes a file or folder name using default built-in cleaning options.
func CleanName(rawName string, isDir bool, hintYM string, stripPrefixes []string) string {
	return CleanNameWithOptions(rawName, isDir, hintYM, stripPrefixes, CleanOptions{})
}

// CleanNameWithOptions normalizes a file or folder name with customizable built-in cleaning rules.
func CleanNameWithOptions(rawName string, isDir bool, hintYM string, stripPrefixes []string, opts CleanOptions) string {
	ext := ""
	stem := strings.TrimSpace(rawName)
	if !isDir {
		if se := SafeFileExt(stem); se != "" {
			ext = se
			stem = strings.TrimSuffix(stem, filepath.Ext(stem))
		}
	}

	// 1. Extract date before stripping prefixes in case date is adjacent.
	dt := ExtractDate(stem)
	if !dt.HasYear() && hintYM != "" {
		if parts := strings.Split(hintYM, "-"); len(parts) == 2 {
			y, _ := strconv.Atoi(parts[0])
			mo, _ := strconv.Atoi(parts[1])
			if y >= 1990 && y <= 2099 && mo >= 1 && mo <= 12 {
				dt.Year = y
				if !dt.HasMonth() {
					dt.Month = mo
				}
			}
		} else if len(hintYM) == 4 {
			if y, err := strconv.Atoi(hintYM); err == nil && y >= 1990 && y <= 2099 {
				dt.Year = y
			}
		}
	}

	if opts.ForcedYear >= 1990 && opts.ForcedYear <= 2099 {
		dt.Year = opts.ForcedYear
	}
	dateFmt := strings.ToLower(strings.TrimSpace(opts.DatePrefixFormat))

	// 2. Strip URL prefixes iteratively (before Emoji & stripPrefixes in both legacy and RegexRules modes).
	if opts.RegexRules == nil && opts.ShouldStripURLPrefix() {
		for i := 0; i < 5; i++ {
			next := reURLPrefix.ReplaceAllString(stem, "")
			if next == stem {
				break
			}
			stem = strings.TrimSpace(next)
		}
	} else if opts.RegexRules != nil {
		for _, r := range *opts.RegexRules {
			if r.Enabled && r.ID == "builtin_url_prefix" && strings.TrimSpace(r.Pattern) != "" {
				if re, err := regexp.Compile(r.Pattern); err == nil {
					for pass := 0; pass < 5; pass++ {
						next := strings.TrimSpace(re.ReplaceAllString(stem, ""))
						if next == stem {
							break
						}
						stem = next
					}
				}
			}
		}
	}

	// 3. Strip Emoji & decorative symbols (if enabled).
	if opts.ShouldStripEmoji() {
		stem = stripEmojiAndDecor(stem)
	}

	// 4. Strip redundant prefixes/tags.
	for _, p := range stripPrefixes {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		stem = strings.ReplaceAll(stem, p, "")
	}

	// 4b. Apply editable RegexRules (if configured) or legacy custom strip regexes.
	if opts.RegexRules != nil {
		for _, r := range *opts.RegexRules {
			if !r.Enabled || r.Mode == "meaningless" || r.ID == "builtin_url_prefix" || r.ID == "builtin_trailing_index" || strings.TrimSpace(r.Pattern) == "" {
				continue
			}
			if re, err := regexp.Compile(r.Pattern); err == nil {
				maxPass := 1
				if r.ID == "builtin_url_prefix" {
					maxPass = 3
				}
				for pass := 0; pass < maxPass; pass++ {
					next := strings.TrimSpace(re.ReplaceAllString(stem, ""))
					if next == stem {
						break
					}
					stem = next
				}
			}
		}
	} else {
		for _, rawRx := range opts.CustomStripRegexes {
			rawRx = strings.TrimSpace(rawRx)
			if rawRx == "" {
				continue
			}
			if re, err := regexp.Compile(rawRx); err == nil {
				stem = re.ReplaceAllString(stem, "")
			}
		}
	}

	// 5. Strip redundant dates & legacy 【今日X-XX】 markers.
	if opts.RegexRules == nil && opts.ShouldStripTodayMarker() {
		stem = reBracketToday.ReplaceAllString(stem, "")
		stem = reTextToday.ReplaceAllString(stem, "")
	}
	if dt.HasYear() && dateFmt != "none" {
		stem = reFullDateDashStrip.ReplaceAllString(stem, " ")
		stem = stripPreservingBoundary(stem, reFullDate8Strip)
		stem = reYearMonth.ReplaceAllString(stem, " ")
		stem = stripPreservingBoundary(stem, reYearOnly)
	}
	// Only strip MM-DD from stem when a date prefix containing month/day will actually be emitted
	// (prevents dropping "11-22" when no year is present and dateFmt omits MM-DD).
	willEmitMD := dateFmt == "" || dateFmt == "auto" || (dt.HasYear() && dateFmt != "none")
	if dt.HasMonth() && dt.HasDay() && willEmitMD {
		mmdd1 := fmt.Sprintf("%02d-%02d", dt.Month, dt.Day)
		mmdd2 := fmt.Sprintf("%d-%d", dt.Month, dt.Day)
		mmdd3 := fmt.Sprintf("%02d月%02d日", dt.Month, dt.Day)
		mmdd4 := fmt.Sprintf("%d月%d日", dt.Month, dt.Day)
		mmdd5 := fmt.Sprintf("%02d月%02d", dt.Month, dt.Day)
		mmdd6 := fmt.Sprintf("%d月%d", dt.Month, dt.Day)
		for _, tok := range []string{mmdd1, mmdd2, mmdd3, mmdd4, mmdd5, mmdd6} {
			stem = strings.ReplaceAll(stem, tok, "")
		}
	}

	// 6. Strip trailing scraper suffixes _1 / (1) (legacy mode; in RegexRules mode handled above + re-applied after date strip).
	stem = strings.TrimSpace(stem)
	if opts.RegexRules == nil && opts.ShouldStripTrailingIndex() {
		stem = reTrailingIndex.ReplaceAllString(stem, "")
	} else if opts.RegexRules != nil {
		for _, r := range *opts.RegexRules {
			if r.Enabled && r.ID == "builtin_trailing_index" && strings.TrimSpace(r.Pattern) != "" {
				if re, err := regexp.Compile(r.Pattern); err == nil {
					stem = re.ReplaceAllString(stem, "")
				}
			}
		}
	}

	// 7. Replace illegal Windows chars and tidy punctuation.
	stem = reIllegalWinChar.ReplaceAllString(stem, " ")
	stem = reMultiUnderscore.ReplaceAllString(stem, "_")
	stem = strings.Trim(stem, " _-.,·~")
	stem = reMultiSpace.ReplaceAllString(stem, " ")

	if opts.RegexRules != nil {
		for _, r := range *opts.RegexRules {
			if r.Enabled && r.Mode == "meaningless" && strings.TrimSpace(r.Pattern) != "" {
				if re, err := regexp.Compile(r.Pattern); err == nil && re.MatchString(stem) {
					stem = ""
					break
				}
			}
		}
	} else if opts.ShouldStripMeaningless() && reMeaningless.MatchString(stem) {
		stem = ""
	}

	var datePrefix string
	switch dateFmt {
	case "none":
		datePrefix = ""
	case "year":
		if dt.HasYear() {
			datePrefix = fmt.Sprintf("%04d", dt.Year)
		}
	case "ym":
		if dt.HasYear() && dt.HasMonth() {
			datePrefix = fmt.Sprintf("%04d-%02d", dt.Year, dt.Month)
		} else if dt.HasYear() {
			datePrefix = fmt.Sprintf("%04d", dt.Year)
		}
	default:
		datePrefix = dt.PrefixString()
	}
	var finalStem string
	switch {
	case datePrefix != "" && stem != "":
		finalStem = datePrefix + " " + stem
	case datePrefix != "":
		finalStem = datePrefix
	case stem != "":
		finalStem = stem
	default:
		finalStem = strings.TrimSuffix(strings.TrimSpace(rawName), filepath.Ext(rawName))
		finalStem = reIllegalWinChar.ReplaceAllString(finalStem, " ")
		finalStem = strings.TrimSpace(finalStem)
		if finalStem == "" {
			finalStem = "未命名"
		}
	}

	if !isDir && ext != "" {
		return finalStem + ext
	}
	return finalStem
}

func stripEmojiAndDecor(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.So, r) || unicode.Is(unicode.Sk, r) {
			continue
		}
		// Supplementary plane emojis (U+1F000..U+1FFFF)
		if r >= 0x1F000 && r <= 0x1FFFF {
			continue
		}
		if r == '⭐' || r == '✨' || r == '🔥' || r == '🔞' || r == '❤' || r == '❗' || r == '\uFE0E' || r == '\uFE0F' || r == '\u200D' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func hasChineseText(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func isMeaninglessName(stem string) bool {
	s := strings.TrimSpace(stem)
	if s == "" {
		return true
	}
	return reMeaningless.MatchString(s)
}

func extractBatchKey(stem string) string {
	s := strings.TrimSpace(stem)
	if m := reBatchPrefix.FindString(s); m != "" {
		return strings.ToLower(strings.TrimRight(m, "_"))
	}
	return ""
}

func isBoundaryPunctOrSpace(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if unicode.IsSpace(r) || r == '_' || r == '-' || r == '.' || r == '/' || r == '[' || r == ']' || r == '(' || r == ')' || r == '【' || r == '】' {
			return true
		}
	}
	return false
}

// stripPreservingBoundary removes matches of a regex whose first and last capturing groups
// are boundary characters (e.g. (^|[^0-9]) and ([^0-9]|$)), without eating those adjacent characters.
func stripPreservingBoundary(s string, re *regexp.Regexp) string {
	for pass := 0; pass < 4; pass++ {
		loc := re.FindStringSubmatchIndex(s)
		if len(loc) < 6 {
			break
		}
		fullStart, fullEnd := loc[0], loc[1]
		preStart, preEnd := loc[2], loc[3]
		postStart, postEnd := loc[len(loc)-2], loc[len(loc)-1]
		pre := ""
		if preStart >= 0 && preEnd >= preStart {
			pre = s[preStart:preEnd]
		}
		post := ""
		if postStart >= 0 && postEnd >= postStart {
			post = s[postStart:postEnd]
		}
		sep := ""
		if pre != "" && post != "" && !isBoundaryPunctOrSpace(pre) && !isBoundaryPunctOrSpace(post) {
			sep = " "
		}
		next := s[:fullStart] + pre + sep + post + s[fullEnd:]
		if next == s {
			break
		}
		s = next
	}
	return s
}
