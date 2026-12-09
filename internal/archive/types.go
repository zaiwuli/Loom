package archive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	CatHotel   = "酒店偷拍"
	CatAuthor  = "大神约拍与私拍泄密"
	CatArchive = "压缩包"
	CatPending = "过渡待定"
	CatCleanup = "待清理"
	CatDelete  = "待删除"
)

// DefaultCategories returns the preset 6-category template aligned with Section 8.3.
func DefaultCategories() []CategoryRule {
	authorSubs := []AuthorRule{
		{Folder: "唐伯虎", Keywords: []string{"唐伯虎"}},
		{Folder: "鱼哥", Keywords: []string{"鱼哥"}},
		{Folder: "山鸡岁月", Keywords: []string{"山鸡岁月"}},
		{Folder: "韦小宝", Keywords: []string{"韦小宝"}},
		{Folder: "SIMAGE", Keywords: []string{"SIMAGE", "simage"}},
		{Folder: "私拍泄密", Keywords: []string{"私拍泄密", "泄密", "流出", "反差", "母狗", "调教"}},
		{Folder: "探花约拍", Keywords: []string{"探花约拍", "探花", "约炮", "约拍", "外围", "兼职", "高端"}},
		{Folder: "其他自拍与人设", Keywords: []string{"自拍", "人设", "网红", "福利姬", "推特", "OnlyFans"}},
	}
	return []CategoryRule{
		{
			ID: "cat_cleanup", Name: CatCleanup, TargetPath: CatCleanup,
			Mode: "junk", DefaultAction: "trash", Priority: 10, Enabled: true, Builtin: true,
		},
		{
			ID: "cat_delete", Name: CatDelete, TargetPath: CatDelete,
			Mode: "quarantine", DefaultAction: "delete", Priority: 20, Enabled: true, Builtin: true,
		},
		{
			ID: "cat_author", Name: CatAuthor, TargetPath: CatAuthor,
			Mode: "keyword_sub", DefaultAction: "file_move", SubRules: authorSubs,
			Priority: 30, Enabled: true, Builtin: true,
		},
		{
			ID: "cat_archive", Name: CatArchive, TargetPath: CatArchive,
			Mode: "archive", DefaultAction: "file_move",
			Extensions: []string{".zip", ".rar", ".7z", ".tar", ".gz", ".001"},
			SubRules: []AuthorRule{
				{Folder: "酒店偷拍", Keywords: []string{"酒店", "偷拍"}},
				{Folder: "泄密", Keywords: []string{"泄密", "流出"}},
				{Folder: "大神", Keywords: []string{"大神"}},
				{Folder: "约炮探花", Keywords: []string{"约炮", "探花", "约拍"}},
			},
			Priority: 40, Enabled: true, Builtin: true,
		},
		{
			ID: "cat_hotel", Name: CatHotel, TargetPath: CatHotel,
			Mode: "date_tree", DefaultAction: "folder_move", Priority: 50, Enabled: true, Builtin: true,
		},
		{
			ID: "cat_pending", Name: CatPending, TargetPath: CatPending,
			Mode: "fallback", DefaultAction: "file_move", Priority: 99, Enabled: true, Builtin: true,
		},
	}
}

// DefaultRuleConfig returns the built-in default rule configuration aligned with the contract.
func DefaultRuleConfig() RuleConfig {
	cats := DefaultCategories()
	var authorRules []AuthorRule
	for _, c := range cats {
		if c.Mode == "keyword_sub" {
			authorRules = append(authorRules, c.SubRules...)
			break
		}
	}
	return RuleConfig{
		DeleteBeforeYear: 2020,
		SmallVideoMB:     100,
		AuthorRules:      authorRules,
		StripPrefixes: []string{
			"新片推荐", "高质酒店偷拍", "《监控破解》", "《居家摄像头破解》",
			"【酒店摄像头】", "【2026酒店偷拍】", "【2025酒店偷拍】",
			"本月佳作", "最新流出", "新片速递", "HD增强版",
			"监控破解", "居家摄像头破解", "酒店摄像头", "酒店偷拍",
		},
		AdExts: []string{".html", ".htm", ".mht", ".txt", ".xlsx", ".url", ".apk", ".nfo", ".lnk"},
		AdKeywords: []string{
			"新址", "回家", "防迷路", "网址", "地址发布", "福利群",
			"推广", "广告", "导航", "最新域名", "扫码", "永久地址",
			"福利APP", "破解软件", "免费看片",
		},
		AdKeywordMaxMB:           20,
		Categories:               cats,
		AutoCleanEmptyDateShells: boolPtr(true),
	}
}

func boolPtr(b bool) *bool { return &b }

type AuthorRule struct {
	Folder   string   `json:"folder"`
	Keywords []string `json:"keywords"`
}

// UnmarshalJSON allows AuthorRule to accept either a full object or a shorthand folder/keyword string.
func (a *AuthorRule) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*a = AuthorRule{}
			return nil
		}
		*a = AuthorRule{Folder: s, Keywords: []string{s}}
		return nil
	}
	type rawAuthorRule AuthorRule
	var aux rawAuthorRule
	if err := json.Unmarshal(trimmed, &aux); err != nil {
		return err
	}
	*a = AuthorRule(aux)
	return nil
}

type CategoryRule struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	TargetPath    string       `json:"target_path"`
	Mode          string       `json:"mode"`           // junk | quarantine | keyword_sub | archive | date_tree | fallback
	DefaultAction string       `json:"default_action"` // file_move | folder_move | trash | cleanup | delete
	Keywords      []string     `json:"keywords,omitempty"`
	Extensions    []string     `json:"extensions,omitempty"`
	SubRules      []AuthorRule `json:"sub_rules,omitempty"`
	Priority      int          `json:"priority"`
	Enabled       bool         `json:"enabled"`
	Builtin       bool         `json:"builtin"`
}

type RegexRule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Pattern     string `json:"pattern"`
	Mode        string `json:"mode,omitempty"` // strip | meaningless
	Enabled     bool   `json:"enabled"`
	Description string `json:"description,omitempty"`
}

// UnmarshalJSON allows RegexRule to accept either a full JSON object
// or a plain regex pattern string (e.g. "^prefix\\d+@+") emitted by external AI rule patches.
func (r *RegexRule) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var pat string
		if err := json.Unmarshal(trimmed, &pat); err != nil {
			return err
		}
		*r = RegexRule{
			Pattern: strings.TrimSpace(pat),
			Mode:    "strip",
			Enabled: true,
		}
		return nil
	}
	type rawRegexRule RegexRule
	var aux struct {
		rawRegexRule
		Regex string `json:"regex,omitempty"`
	}
	if err := json.Unmarshal(trimmed, &aux); err != nil {
		return err
	}
	out := RegexRule(aux.rawRegexRule)
	if strings.TrimSpace(out.Pattern) == "" && strings.TrimSpace(aux.Regex) != "" {
		out.Pattern = strings.TrimSpace(aux.Regex)
	}
	*r = out
	return nil
}

func DefaultRegexRules() []RegexRule {
	return []RegexRule{
		{
			ID:          "builtin_url_prefix",
			Name:        "清除开头网址前缀",
			Pattern:     `(?i)^(?:\[email[\s\xa0]+protected\]@*\s*|\[[^\]]*url[^\]]*\]\s*|https?://[^\s/]+[/\s@_-]*|(?:www\.)?[a-z0-9][a-z0-9.-]*\.(?:com|net|org|la|cc|tv|me|vip|xyz|top|info|club|cn)(?:[@_\-\s\[]+|$))`,
			Mode:        "strip",
			Enabled:     true,
			Description: "剥离文件名开头的广告网址或域名@前缀",
		},
		{
			ID:          "builtin_today_marker",
			Name:        "清除【今日X月X日】标记",
			Pattern:     `(?:[【\[]\s*今日\s*\d{1,2}\s*[-./月]\s*\d{1,2}\s*日?\s*[】\]]|今日\s*\d{1,2}\s*月\s*\d{1,2}\s*日)`,
			Mode:        "strip",
			Enabled:     true,
			Description: "清除发布日期临时标签",
		},
		{
			ID:          "builtin_trailing_index",
			Name:        "清除末尾 (1) 重复序号",
			Pattern:     `(?:\s*[\(（]\d{1,3}[\)）])$`,
			Mode:        "strip",
			Enabled:     false,
			Description: "默认关闭以防误删合集分集号 (1)~(30)；按需手动开启",
		},
		{
			ID:          "builtin_meaningless",
			Name:        "过滤无意义文件名",
			Pattern:     `(?i)^(?:img[_\-]?\d+|mp4[_\-]?\d+|vid[_\-]?\d+|v\d+|p\d+|\d{1,12}|video|movie|new)$`,
			Mode:        "meaningless",
			Enabled:     true,
			Description: "命中后清空无意义主名，优先使用日期或外层目录名",
		},
	}
}

type CleanOptions struct {
	StripURLPrefix     *bool        `json:"strip_url_prefix,omitempty"`
	StripEmoji         *bool        `json:"strip_emoji,omitempty"`
	StripTodayMarker   *bool        `json:"strip_today_marker,omitempty"`
	StripTrailingIndex *bool        `json:"strip_trailing_index,omitempty"`
	StripMeaningless   *bool        `json:"strip_meaningless,omitempty"`
	DatePrefixFormat   string       `json:"date_prefix_format,omitempty"` // auto | ym | year | none
	CustomStripRegexes []string     `json:"custom_strip_regexes,omitempty"`
	RegexRules         *[]RegexRule `json:"regex_rules,omitempty"`
	ForcedYear         int          `json:"-"`
}

func (o CleanOptions) ShouldStripURLPrefix() bool {
	return o.StripURLPrefix == nil || *o.StripURLPrefix
}
func (o CleanOptions) ShouldStripEmoji() bool { return o.StripEmoji == nil || *o.StripEmoji }
func (o CleanOptions) ShouldStripTodayMarker() bool {
	return o.StripTodayMarker == nil || *o.StripTodayMarker
}
func (o CleanOptions) ShouldStripTrailingIndex() bool {
	return o.StripTrailingIndex != nil && *o.StripTrailingIndex
}
func (o CleanOptions) ShouldStripMeaningless() bool {
	return o.StripMeaningless == nil || *o.StripMeaningless
}

type FolderYearOverride struct {
	CID     string `json:"cid,omitempty"`
	Keyword string `json:"keyword,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Year    int    `json:"year"`
}

func isNumericCID(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 4 || s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type MediaExtensions struct {
	Video    []string `json:"video,omitempty"`
	Image    []string `json:"image,omitempty"`
	Audio    []string `json:"audio,omitempty"`
	Archive  []string `json:"archive,omitempty"`
	Subtitle []string `json:"subtitle,omitempty"`
}

func DefaultVideoExts() []string {
	return []string{".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".ts", ".m4v", ".rmvb", ".webm", ".mpg", ".mpeg"}
}
func DefaultImageExts() []string {
	return []string{".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp", ".heic"}
}
func DefaultAudioExts() []string {
	return []string{".mp3", ".flac", ".wav", ".aac", ".m4a", ".ogg"}
}
func DefaultArchiveExts() []string {
	return []string{".zip", ".rar", ".7z", ".tar", ".gz", ".001"}
}
func DefaultSubtitleExts() []string {
	return []string{".srt", ".ass", ".ssa", ".vtt", ".sub", ".sup"}
}

func normalizeExtSlice(exts, fallback []string) []string {
	src := exts
	if len(src) == 0 {
		src = fallback
	}
	seen := make(map[string]bool, len(src))
	out := make([]string, 0, len(src))
	for _, raw := range src {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), fallback...)
	}
	return out
}

func extSliceToSet(exts []string) map[string]bool {
	m := make(map[string]bool, len(exts))
	for _, e := range exts {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" {
			if !strings.HasPrefix(e, ".") {
				e = "." + e
			}
			m[e] = true
		}
	}
	return m
}

type RuleConfig struct {
	DeleteBeforeYear         int                  `json:"delete_before_year"`
	SmallVideoMB             float64              `json:"small_video_mb"`
	AuthorRules              []AuthorRule         `json:"author_rules"`
	StripPrefixes            []string             `json:"strip_prefixes"`
	AdExts                   []string             `json:"ad_exts"`
	AdKeywords               []string             `json:"ad_keywords"`
	AdKeywordMaxMB           float64              `json:"ad_keyword_max_mb"`
	DefaultOutputRootCID     string               `json:"default_output_root_cid"`
	SplitPhotoSet            bool                 `json:"split_photo_set"`
	AutoCleanEmptyDateShells *bool                `json:"auto_clean_empty_date_shells"`
	Categories               []CategoryRule       `json:"categories"`
	CleanOptions             CleanOptions         `json:"clean_options"`
	FolderYearOverrides      []FolderYearOverride `json:"folder_year_overrides"`
	MediaExtensions          MediaExtensions      `json:"media_extensions"`
}

type ScheduleConfig struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Enabled           bool   `json:"enabled"`
	CronExpr          string `json:"cron_expr"`
	TargetKey         string `json:"target_key"`
	TargetCID         string `json:"target_cid"`
	OutputRootCID     string `json:"output_root_cid"`
	RecentDays        int    `json:"recent_days"`
	Depth             int    `json:"depth"`
	Policy            string `json:"policy"` // plan_only | auto_safe_only
	MaxAutoItems      int    `json:"max_auto_items"`
	PauseArkScheduler bool   `json:"pause_ark_scheduler"`
	LastRunAt         int64  `json:"last_run_at,omitempty"`
	LastStatus        string `json:"last_status,omitempty"`
	LastPlanID        string `json:"last_plan_id,omitempty"`
	LastSummary       string `json:"last_summary,omitempty"`
	NextRunAt         int64  `json:"next_run_at,omitempty"`
}

// SnapshotExport mirrors Ark's /api/v1/organizer/center/snapshot/export?format=json payload.
// Normalize ensures backward compatibility for legacy RuleConfig records without categories/ai_assist.
func (cfg *RuleConfig) Normalize() {
	if cfg.DeleteBeforeYear < 0 || (cfg.DeleteBeforeYear > 0 && cfg.DeleteBeforeYear < 1990) || cfg.DeleteBeforeYear > 2099 {
		cfg.DeleteBeforeYear = 2020
	}
	if len(cfg.Categories) == 0 {
		cfg.Categories = DefaultCategories()
		// Preserve legacy author_rules if present.
		if len(cfg.AuthorRules) > 0 {
			for i := range cfg.Categories {
				if cfg.Categories[i].Mode == "keyword_sub" {
					cfg.Categories[i].SubRules = append([]AuthorRule(nil), cfg.AuthorRules...)
					break
				}
			}
		}
	}
	hasFallback := false
	for i := range cfg.Categories {
		c := &cfg.Categories[i]
		if c.ID == "" {
			c.ID = fmt.Sprintf("cat_custom_%d", i+1)
		}
		c.Name = strings.TrimSpace(c.Name)
		c.TargetPath = normalizeRel(c.TargetPath)
		if c.Name == "" {
			if c.TargetPath != "" {
				c.Name = c.TargetPath
			} else {
				c.Name = fmt.Sprintf("自定义分类%d", i+1)
			}
		}
		if c.TargetPath == "" {
			c.TargetPath = c.Name
		}
		switch strings.TrimSpace(c.Mode) {
		case "junk", "quarantine", "keyword_sub", "archive", "date_tree", "fallback":
			c.Mode = strings.TrimSpace(c.Mode)
		default:
			c.Mode = "keyword_sub"
		}
		if strings.TrimSpace(c.DefaultAction) == "" {
			c.DefaultAction = "file_move"
		}
		if len(c.Keywords) > 0 {
			cleanKW := make([]string, 0, len(c.Keywords))
			for _, kw := range c.Keywords {
				kw = strings.TrimSpace(kw)
				if kw != "" {
					cleanKW = append(cleanKW, kw)
				}
			}
			c.Keywords = cleanKW
		}
		if len(c.Extensions) > 0 {
			cleanExt := make([]string, 0, len(c.Extensions))
			for _, ext := range c.Extensions {
				ext = strings.ToLower(strings.TrimSpace(ext))
				if ext == "" {
					continue
				}
				if !strings.HasPrefix(ext, ".") {
					ext = "." + ext
				}
				cleanExt = append(cleanExt, ext)
			}
			c.Extensions = cleanExt
		}
		if len(c.SubRules) > 0 {
			cleanSubs := make([]AuthorRule, 0, len(c.SubRules))
			for _, sr := range c.SubRules {
				folder := normalizeRel(sr.Folder)
				kws := make([]string, 0, len(sr.Keywords))
				for _, kw := range sr.Keywords {
					kw = strings.TrimSpace(kw)
					if kw != "" {
						kws = append(kws, kw)
					}
				}
				if folder == "" && len(kws) == 0 {
					continue
				}
				cleanSubs = append(cleanSubs, AuthorRule{Folder: folder, Keywords: kws})
			}
			c.SubRules = cleanSubs
		}
		if c.Priority <= 0 {
			c.Priority = 50
		}
		if c.Mode == "fallback" {
			hasFallback = true
		}
		// Sync primary keyword_sub category -> AuthorRules mirror.
		if c.Mode == "keyword_sub" && c.Enabled && len(c.SubRules) > 0 {
			cfg.AuthorRules = append([]AuthorRule(nil), c.SubRules...)
		}
	}
	if !hasFallback {
		cfg.Categories = append(cfg.Categories, CategoryRule{
			ID: "cat_pending", Name: CatPending, TargetPath: CatPending,
			Mode: "fallback", DefaultAction: "file_move", Priority: 99, Enabled: true, Builtin: true,
		})
	}
	sort.SliceStable(cfg.Categories, func(i, j int) bool {
		return cfg.Categories[i].Priority < cfg.Categories[j].Priority
	})
	cfg.DefaultOutputRootCID = strings.TrimSpace(cfg.DefaultOutputRootCID)
	if cfg.AutoCleanEmptyDateShells == nil {
		cfg.AutoCleanEmptyDateShells = boolPtr(true)
	}
	if cfg.CleanOptions.StripURLPrefix == nil {
		cfg.CleanOptions.StripURLPrefix = boolPtr(true)
	}
	if cfg.CleanOptions.StripEmoji == nil {
		cfg.CleanOptions.StripEmoji = boolPtr(true)
	}
	if cfg.CleanOptions.StripTodayMarker == nil {
		cfg.CleanOptions.StripTodayMarker = boolPtr(true)
	}
	if cfg.CleanOptions.StripTrailingIndex == nil {
		cfg.CleanOptions.StripTrailingIndex = boolPtr(false)
	}
	if cfg.CleanOptions.StripMeaningless == nil {
		cfg.CleanOptions.StripMeaningless = boolPtr(true)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.CleanOptions.DatePrefixFormat)) {
	case "ym", "year", "none":
		cfg.CleanOptions.DatePrefixFormat = strings.ToLower(strings.TrimSpace(cfg.CleanOptions.DatePrefixFormat))
	default:
		cfg.CleanOptions.DatePrefixFormat = "auto"
	}
	cleanedRegexes := make([]string, 0)
	for _, rx := range cfg.CleanOptions.CustomStripRegexes {
		rx = strings.TrimSpace(rx)
		if rx != "" {
			cleanedRegexes = append(cleanedRegexes, rx)
		}
	}
	cfg.CleanOptions.CustomStripRegexes = cleanedRegexes
	if cfg.CleanOptions.RegexRules == nil {
		seeded := DefaultRegexRules()
		// Honor legacy boolean toggles when migrating
		for i := range seeded {
			switch seeded[i].ID {
			case "builtin_url_prefix":
				seeded[i].Enabled = cfg.CleanOptions.ShouldStripURLPrefix()
			case "builtin_today_marker":
				seeded[i].Enabled = cfg.CleanOptions.ShouldStripTodayMarker()
			case "builtin_trailing_index":
				seeded[i].Enabled = cfg.CleanOptions.ShouldStripTrailingIndex()
			case "builtin_meaningless":
				seeded[i].Enabled = cfg.CleanOptions.ShouldStripMeaningless()
			}
		}
		for idx, rx := range cleanedRegexes {
			seeded = append(seeded, RegexRule{
				ID:      fmt.Sprintf("custom_rx_%d", idx+1),
				Name:    fmt.Sprintf("自定义正则 %d", idx+1),
				Pattern: rx,
				Mode:    "strip",
				Enabled: true,
			})
		}
		cfg.CleanOptions.RegexRules = &seeded
	} else {
		filtered := make([]RegexRule, 0, len(*cfg.CleanOptions.RegexRules))
		for i, r := range *cfg.CleanOptions.RegexRules {
			pat := strings.TrimSpace(r.Pattern)
			if pat == "" {
				continue
			}
			id := strings.TrimSpace(r.ID)
			if id == "" {
				id = fmt.Sprintf("rx_%d", i+1)
			}
			name := strings.TrimSpace(r.Name)
			if name == "" {
				name = fmt.Sprintf("正则规则 %d", i+1)
			}
			mode := strings.ToLower(strings.TrimSpace(r.Mode))
			if mode != "meaningless" {
				mode = "strip"
			}
			desc := strings.TrimSpace(r.Description)
			if id == "builtin_url_prefix" && pat == `(?i)^(?:\[[^\]]*url[^\]]*\]\s*|https?://[^\s/]+[/\s@_-]*|(?:www\.)?[a-z0-9][a-z0-9.-]*\.(?:com|net|org|la|cc|tv|me|vip|xyz|top|info|club|cn)[@_\-\s]+)` {
				pat = `(?i)^(?:\[email[\s\xa0]+protected\]@*\s*|\[[^\]]*url[^\]]*\]\s*|https?://[^\s/]+[/\s@_-]*|(?:www\.)?[a-z0-9][a-z0-9.-]*\.(?:com|net|org|la|cc|tv|me|vip|xyz|top|info|club|cn)(?:[@_\-\s\[]+|$))`
			}
			if id == "builtin_trailing_index" && pat == `(?:\s*[\(（]\d{1,3}[\)）]|\s*_\d{1,3})$` {
				pat = `(?:\s*[\(（]\d{1,3}[\)）])$`
				if name == "清除末尾 (1) / _1 序号" {
					name = "清除末尾 (1) 重复序号"
				}
				desc = "去除重复下载产生的括号编号（保留 _01/_02 分段序号）"
			}
			filtered = append(filtered, RegexRule{
				ID:          id,
				Name:        name,
				Pattern:     pat,
				Mode:        mode,
				Enabled:     r.Enabled,
				Description: desc,
			})
		}
		cfg.CleanOptions.RegexRules = &filtered
	}

	validOverrides := make([]FolderYearOverride, 0)
	for _, ov := range cfg.FolderYearOverrides {
		if ov.Year < 1990 || ov.Year > 2099 {
			continue
		}
		cid := strings.TrimSpace(ov.CID)
		kw := strings.TrimSpace(ov.Keyword)
		folder := strings.TrimSpace(ov.Folder)
		if cid == "" && isNumericCID(kw) {
			cid = kw
			kw = ""
		} else if cid == "" && kw == "" && isNumericCID(folder) {
			cid = folder
			folder = ""
		}
		if cid != "" {
			validOverrides = append(validOverrides, FolderYearOverride{CID: cid, Folder: folder, Year: ov.Year})
			continue
		}
		if kw == "" {
			kw = folder
		}
		if kw != "" {
			validOverrides = append(validOverrides, FolderYearOverride{Keyword: kw, Year: ov.Year})
		}
	}
	cfg.FolderYearOverrides = validOverrides

	cfg.MediaExtensions.Video = normalizeExtSlice(cfg.MediaExtensions.Video, DefaultVideoExts())
	cfg.MediaExtensions.Image = normalizeExtSlice(cfg.MediaExtensions.Image, DefaultImageExts())
	cfg.MediaExtensions.Audio = normalizeExtSlice(cfg.MediaExtensions.Audio, DefaultAudioExts())
	cfg.MediaExtensions.Archive = normalizeExtSlice(cfg.MediaExtensions.Archive, DefaultArchiveExts())
	cfg.MediaExtensions.Subtitle = normalizeExtSlice(cfg.MediaExtensions.Subtitle, DefaultSubtitleExts())
}

func (cfg RuleConfig) EffectiveVideoExts() map[string]bool {
	return extSliceToSet(normalizeExtSlice(cfg.MediaExtensions.Video, DefaultVideoExts()))
}

func (cfg RuleConfig) EffectiveImageExts() map[string]bool {
	return extSliceToSet(normalizeExtSlice(cfg.MediaExtensions.Image, DefaultImageExts()))
}

func (cfg RuleConfig) EffectiveArchiveExts() map[string]bool {
	return extSliceToSet(normalizeExtSlice(cfg.MediaExtensions.Archive, DefaultArchiveExts()))
}

func (cfg RuleConfig) MatchFolderYearOverride(pathStr string) int {
	return cfg.MatchFolderYearOverrideWithCIDs(pathStr, nil)
}

// MatchFolderYearOverrideWithCIDs checks explicit CID=Year rules first (nearest ancestor CID wins),
// then falls back to legacy folder keyword overrides for backward compatibility.
func (cfg RuleConfig) MatchFolderYearOverrideWithCIDs(pathStr string, ancestorCIDs []string) int {
	if len(cfg.FolderYearOverrides) == 0 {
		return 0
	}
	if len(ancestorCIDs) > 0 {
		cidYear := make(map[string]int, len(cfg.FolderYearOverrides))
		for _, ov := range cfg.FolderYearOverrides {
			if ov.Year < 1990 || ov.Year > 2099 {
				continue
			}
			cid := strings.TrimSpace(ov.CID)
			if cid == "" && isNumericCID(ov.Keyword) {
				cid = strings.TrimSpace(ov.Keyword)
			}
			if cid != "" {
				cidYear[cid] = ov.Year
			}
		}
		for _, cid := range ancestorCIDs {
			c := strings.TrimSpace(cid)
			if y, ok := cidYear[c]; ok && y >= 1990 && y <= 2099 {
				return y
			}
		}
	}
	if pathStr == "" {
		return 0
	}
	lower := strings.ToLower(pathStr)
	for _, ov := range cfg.FolderYearOverrides {
		if ov.Year < 1990 || ov.Year > 2099 {
			continue
		}
		if strings.TrimSpace(ov.CID) != "" || isNumericCID(ov.Keyword) {
			continue
		}
		kw := strings.ToLower(strings.TrimSpace(ov.Keyword))
		if kw != "" && strings.Contains(lower, kw) {
			return ov.Year
		}
	}
	return 0
}

func (cfg RuleConfig) ShouldAutoCleanEmptyDateShells() bool {
	return cfg.AutoCleanEmptyDateShells == nil || *cfg.AutoCleanEmptyDateShells
}

func normalizeRel(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.Trim(p, "/")
	return p
}
