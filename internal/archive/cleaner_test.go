package archive

import "testing"

func TestCleanNameWithOptionsDateAndPartNumbers(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.Normalize()

	cases := []struct {
		name  string
		input string
		isDir bool
		want  string
	}{
		{
			name:  "preserve Han char before YYYYMMDD, strip HHMMSS time, preserve _02 part index (dir)",
			input: "www.98T.la@短尾小喵20261127_212450_02",
			isDir: true,
			want:  "2026-11-27 短尾小喵_02",
		},
		{
			name:  "preserve Han char before YYYYMMDD, strip HHMMSS time, preserve _02 part index (file)",
			input: "www.98T.la@短尾小喵20261127_212450_02.mp4",
			isDir: false,
			want:  "2026-11-27 短尾小喵_02.mp4",
		},
		{
			name:  "collapse double underscore after stripping date+time",
			input: "www.98T.la@短尾小喵_20261127_212450_01.mp4",
			isDir: false,
			want:  "2026-11-27 短尾小喵_01.mp4",
		},
		{
			name:  "no trailing part index",
			input: "www.98T.la@短尾小喵20261127_212450.mp4",
			isDir: false,
			want:  "2026-11-27 短尾小喵.mp4",
		},
		{
			name:  "preserve Han chars around year-only date and keep collection (1) by default",
			input: "www.98T.la@短尾小喵2026合集 (1).mp4",
			isDir: false,
			want:  "2026 短尾小喵 合集 (1).mp4",
		},
		{
			name:  "strip Cloudflare [email protected]@ stacked with domain",
			input: "[email\u00a0protected]@www.98T.la@-鱼哥20261127_212450_01.mp4",
			isDir: false,
			want:  "2026-11-27 鱼哥_01.mp4",
		},
		{
			name:  "dash date with HH-MM-SS time",
			input: "2026-11-27_21-24-50_短尾小喵_02.mp4",
			isDir: false,
			want:  "2026-11-27 短尾小喵_02.mp4",
		},
		{
			name:  "leading YYYYMMDD date with underscore",
			input: "20261127_短尾小喵.mp4",
			isDir: false,
			want:  "2026-11-27 短尾小喵.mp4",
		},
		{
			name:  "preserve month-day prefix when year is absent and strip emoji variation selector",
			input: "www.98T.la@11-22流出酒店偷拍❤️红内裤眼镜小伙.mp4",
			isDir: false,
			want:  "11-22 流出红内裤眼镜小伙.mp4",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CleanNameWithOptions(tc.input, tc.isDir, "", cfg.StripPrefixes, cfg.CleanOptions)
			if got != tc.want {
				t.Fatalf("CleanNameWithOptions(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}

	// dateFmt="year" with month-day only must NOT drop 11-22 from stem since no year prefix is emitted.
	yearOnlyOpts := cfg.CleanOptions
	yearOnlyOpts.DatePrefixFormat = "year"
	gotYearFmt := CleanNameWithOptions("www.98T.la@11-22流出酒店偷拍❤️测试.mp4", false, "", cfg.StripPrefixes, yearOnlyOpts)
	if gotYearFmt != "11-22流出测试.mp4" {
		t.Fatalf("year-only dateFmt dropped month-day: got %q, want %q", gotYearFmt, "11-22流出测试.mp4")
	}
}

func TestNormalizeMigratesLegacyTrailingIndexRegex(t *testing.T) {
	legacy := []RegexRule{
		{
			ID:      "builtin_trailing_index",
			Name:    "清除末尾 (1) / _1 序号",
			Pattern: `(?:\s*[\(（]\d{1,3}[\)）]|\s*_\d{1,3})$`,
			Mode:    "strip",
			Enabled: true,
		},
	}
	cfg := DefaultRuleConfig()
	cfg.CleanOptions.RegexRules = &legacy
	cfg.Normalize()

	if cfg.CleanOptions.RegexRules == nil || len(*cfg.CleanOptions.RegexRules) != 1 {
		t.Fatalf("expected 1 regex rule after normalize")
	}
	got := (*cfg.CleanOptions.RegexRules)[0].Pattern
	want := `(?:\s*[\(（]\d{1,3}[\)）])$`
	if got != want {
		t.Fatalf("migrated pattern = %q, want %q", got, want)
	}
}
