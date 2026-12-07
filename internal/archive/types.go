package archive

import (
	"fmt"
	"strings"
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
		SmallVideoDirs:   []string{},
		AuthorRules:      authorRules,
		StripPrefixes: []string{
			"新片推荐", "高质酒店偷拍", "《监控破解》", "《居家摄像头破解》",
			"【酒店摄像头】", "【2026酒店偷拍】", "【2025酒店偷拍】",
			"本月佳作", "最新流出", "新片速递", "HD增强版",
			"监控破解", "居家摄像头破解", "酒店摄像头", "酒店偷拍",
		},
		AdExts: []string{".html", ".htm", ".txt", ".xlsx", ".url", ".apk", ".nfo", ".lnk"},
		AdKeywords: []string{
			"新址", "回家", "防迷路", "网址", "地址发布", "福利群",
			"推广", "广告", "导航", "最新域名", "扫码", "永久地址",
			"福利APP", "破解软件", "免费看片",
		},
		AdKeywordMaxMB:           20,
		DedupKeepPolicy:          "cleanest",
		Categories:               cats,
		AutoCleanEmptyDateShells: boolPtr(true),
	}
}

func boolPtr(b bool) *bool { return &b }

type StatusResponse struct {
	App                string     `json:"app"`
	Version            string     `json:"version"`
	ListenAddr         string     `json:"listen_addr"`
	ArkBaseURL         string     `json:"ark_base_url"`
	ArkReachable       bool       `json:"ark_reachable"`
	ArkP115Enabled     bool       `json:"ark_p115_enabled"`
	ArkCircuitOpen     bool       `json:"ark_circuit_open"`
	ArkSchedulerPaused bool       `json:"ark_scheduler_paused"`
	ArkCenterStatus    string     `json:"ark_center_status"`
	ActiveRunID        string     `json:"active_run_id"`
	Auth               AuthStatus `json:"auth"`
}

type AuthStatus struct {
	NoAuthMode    bool `json:"no_auth_mode"`
	Authenticated bool `json:"authenticated"`
}

type TargetOption struct {
	ID        string `json:"id,omitempty"`
	TargetKey string `json:"target_key"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	CID       string `json:"cid"`
	Depth     int    `json:"depth"`
	Source    string `json:"source"`
	Deletable bool   `json:"deletable"`
}

type CreateTargetRequest struct {
	Name  string `json:"name"`
	CID   string `json:"cid"`
	Depth int    `json:"depth"`
}

type ArkSourceOption struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`   // cloud | local
	Detail  string `json:"detail"` // cid or local path
	Enabled bool   `json:"enabled"`
}

type ScanRequest struct {
	Name          string `json:"name"`
	TargetKey     string `json:"target_key"`
	TargetCID     string `json:"target_cid"`
	OutputRootCID string `json:"output_root_cid"`
	RecentDays    int    `json:"recent_days"`
	Depth         int    `json:"depth"`
	ForceRefresh  bool   `json:"force_refresh"`
}

type PlanSummary struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	TargetKey          string         `json:"target_key"`
	RootCID            string         `json:"root_cid"`
	OutputRootCID      string         `json:"output_root_cid"`
	RecentDays         int            `json:"recent_days"`
	Status             string         `json:"status"`
	SnapshotFileCount  int            `json:"snapshot_file_count"`
	TotalItems         int            `json:"total_items"`
	ReviewPendingCount int            `json:"review_pending_count"`
	ReadyMoveCount     int            `json:"ready_move_count"`
	ReadyTrashCount    int            `json:"ready_trash_count"`
	SkippedCount       int            `json:"skipped_count"`
	ArkLockedCount     int            `json:"ark_locked_count"`
	CategoryCounts     map[string]int `json:"category_counts"`
	ReviewReasonCounts map[string]int `json:"review_reason_counts"`
	DryRunPassed       bool           `json:"dry_run_passed"`
	LastDryRunAt       int64          `json:"last_dry_run_at,omitempty"`
	LastRunID          string         `json:"last_run_id,omitempty"`
	CreatedAt          int64          `json:"created_at"`
	UpdatedAt          int64          `json:"updated_at"`
}

type PlanItem struct {
	ID               string        `json:"id"`
	PlanID           string        `json:"plan_id"`
	ActionType       string        `json:"action_type"` // file_move | folder_move | trash | cleanup | delete
	ExecPhase        int           `json:"exec_phase"`  // 0=trash, 1=cleanup/delete, 2=folder_move, 3=file_move
	Category         string        `json:"category"`
	SubBucket        string        `json:"sub_bucket"`
	SrcPath          string        `json:"src_path"`
	DstPath          string        `json:"dst_path"`
	SuggestedDstPath string        `json:"suggested_dst_path"`
	FID              string        `json:"fid"`
	SrcCID           string        `json:"src_cid"`
	SHA1             string        `json:"sha1"`
	SizeBytes        int64         `json:"size_bytes"`
	IsDir            bool          `json:"is_dir"`
	ChildCount       int           `json:"child_count"`
	Confidence       string        `json:"confidence"` // high | medium | low
	ReviewRequired   bool          `json:"review_required"`
	ReviewReason     string        `json:"review_reason"`
	DecisionStatus   string        `json:"decision_status"` // auto_ready | pending_review | approved | skipped | executed | failed
	Rollbackable     bool          `json:"rollbackable"`
	ArkLocked        bool          `json:"ark_locked"`
	RuleReason       string        `json:"rule_reason"`
	GroupKey         string        `json:"group_key"`
	AISuggestion     *AISuggestion `json:"ai_suggestion,omitempty"`
}

type ItemQuery struct {
	ReviewOnly     bool
	ReviewReason   string
	Category       string
	ActionType     string
	DecisionStatus string
	ArkLocked      *bool
	Query          string
	Page           int
	PageSize       int
}

type ItemDecisionRequest struct {
	Decision      string `json:"decision"` // approve | trash | move_delete | move_cleanup | skip | reset
	Category      string `json:"category"`
	YearMonth     string `json:"year_month"`
	AuthorOrSub   string `json:"author_or_sub"`
	CustomName    string `json:"custom_name"`
	CustomDstPath string `json:"custom_dst_path"`
}

type BatchDecisionRequest struct {
	ItemIDs     []string `json:"item_ids"`
	Decision    string   `json:"decision"`
	Category    string   `json:"category"`
	YearMonth   string   `json:"year_month"`
	AuthorOrSub string   `json:"author_or_sub"`
}

type ExecuteRequest struct {
	DryRun             bool     `json:"dry_run"`
	Scope              string   `json:"scope"` // all_ready | approved_only | selected
	ItemIDs            []string `json:"item_ids"`
	ConfirmTrash       bool     `json:"confirm_trash"`
	RefreshArkSnapshot *bool    `json:"refresh_ark_snapshot,omitempty"`
	SyncJunkSHA1       *bool    `json:"sync_junk_sha1,omitempty"`
	BatchSize          int      `json:"batch_size"`
	BatchIntervalSec   int      `json:"batch_interval_sec"`
}

type RunSummary struct {
	Trashed             int  `json:"trashed"`
	Moved               int  `json:"moved"`
	Renamed             int  `json:"renamed"`
	Skipped             int  `json:"skipped"`
	Failed              int  `json:"failed"`
	RollbackableEntries int  `json:"rollbackable_entries"`
	SHA1Synced          int  `json:"sha1_synced"`
	ArkSnapshotRefresh  bool `json:"ark_snapshot_refreshed"`
}

type RunState struct {
	RunID         string     `json:"run_id"`
	PlanID        string     `json:"plan_id"`
	Mode          string     `json:"mode"`   // scan | dry_run | exec | rollback
	Status        string     `json:"status"` // queued | running | done | cancelled | failed
	Phase         int        `json:"phase"`  // 0..3
	BatchCur      int        `json:"batch_cur"`
	BatchTotal    int        `json:"batch_total"`
	ProgressCur   int        `json:"progress_cur"`
	ProgressTotal int        `json:"progress_total"`
	StageLabel    string     `json:"stage_label"`
	Summary       RunSummary `json:"summary"`
	Logs          []string   `json:"logs"`
	Errors        []string   `json:"errors,omitempty"`
	StartedAt     int64      `json:"started_at"`
	FinishedAt    int64      `json:"finished_at,omitempty"`
}

type TrashAuditEntry struct {
	ID         string `json:"id"`
	RunID      string `json:"run_id"`
	FID        string `json:"fid"`
	SrcCID     string `json:"src_cid"`
	Name       string `json:"name"`
	SrcPath    string `json:"src_path"`
	SHA1       string `json:"sha1"`
	SizeBytes  int64  `json:"size_bytes"`
	Reason     string `json:"reason"`
	SHA1Synced bool   `json:"sha1_synced"`
	DeletedAt  int64  `json:"deleted_at"`
}

type AuthorRule struct {
	Folder   string   `json:"folder"`
	Keywords []string `json:"keywords"`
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

type AISuggestion struct {
	Category      string  `json:"category"`
	SubBucket     string  `json:"sub_bucket,omitempty"`
	SuggestedName string  `json:"suggested_name"`
	Confidence    float64 `json:"confidence"`
	Reason        string  `json:"reason"`
	Model         string  `json:"model"`
	GeneratedAt   int64   `json:"generated_at"`
}

type RegexRule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Pattern     string `json:"pattern"`
	Mode        string `json:"mode,omitempty"` // strip | meaningless
	Enabled     bool   `json:"enabled"`
	Description string `json:"description,omitempty"`
}

func DefaultRegexRules() []RegexRule {
	return []RegexRule{
		{
			ID:          "builtin_url_prefix",
			Name:        "清除开头网址前缀",
			Pattern:     `(?i)^(?:\[[^\]]*url[^\]]*\]\s*|https?://[^\s/]+[/\s@_-]*|(?:www\.)?[a-z0-9][a-z0-9.-]*\.(?:com|net|org|la|cc|tv|me|vip|xyz|top|info|club|cn)[@_\-\s]+)`,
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
			Name:        "清除末尾 (1) / _1 序号",
			Pattern:     `(?:\s*[\(（]\d{1,3}[\)）]|\s*_\d{1,3})$`,
			Mode:        "strip",
			Enabled:     true,
			Description: "去除重复下载产生的末尾编号",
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
	return o.StripTrailingIndex == nil || *o.StripTrailingIndex
}
func (o CleanOptions) ShouldStripMeaningless() bool {
	return o.StripMeaningless == nil || *o.StripMeaningless
}

type FolderYearOverride struct {
	Keyword string `json:"keyword"`
	Folder  string `json:"folder,omitempty"`
	Year    int    `json:"year"`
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
	SmallVideoDirs           []string             `json:"small_video_dirs"`
	AuthorRules              []AuthorRule         `json:"author_rules"`
	StripPrefixes            []string             `json:"strip_prefixes"`
	AdExts                   []string             `json:"ad_exts"`
	AdKeywords               []string             `json:"ad_keywords"`
	AdKeywordMaxMB           float64              `json:"ad_keyword_max_mb"`
	DedupKeepPolicy          string               `json:"dedup_keep_policy"` // cleanest | newest | oldest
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
type SnapshotExport struct {
	CreatedAt   int64                `json:"created_at"`
	ExpiresAt   int64                `json:"expires_at"`
	TargetKeys  []string             `json:"target_keys"`
	TargetNames []string             `json:"target_names"`
	FileCount   int                  `json:"file_count"`
	Files       []SnapshotExportFile `json:"files"`
}

type SnapshotExportFile struct {
	TargetKey  string `json:"target_key"`
	TargetName string `json:"target_name"`
	Scope      string `json:"scope"`
	RelPath    string `json:"rel_path"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	SHA1       string `json:"sha1"`
	FID        string `json:"fid"`
	CID        string `json:"cid"`
	ModTime    int64  `json:"mod_time,omitempty"`
}

const (
	CatHotel   = "酒店偷拍"
	CatAuthor  = "大神约拍与私拍泄密"
	CatArchive = "压缩包"
	CatPending = "过渡待定"
	CatCleanup = "待清理"
	CatDelete  = "待删除"
)

// Normalize ensures backward compatibility for legacy RuleConfig records without categories/ai_assist.
func (cfg *RuleConfig) Normalize() {
	if cfg.DeleteBeforeYear < 1990 || cfg.DeleteBeforeYear > 2099 {
		cfg.DeleteBeforeYear = 2020
	}
	if cfg.DedupKeepPolicy == "" {
		cfg.DedupKeepPolicy = "cleanest"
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
		cfg.CleanOptions.StripTrailingIndex = boolPtr(true)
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
			filtered = append(filtered, RegexRule{
				ID:          id,
				Name:        name,
				Pattern:     pat,
				Mode:        mode,
				Enabled:     r.Enabled,
				Description: strings.TrimSpace(r.Description),
			})
		}
		cfg.CleanOptions.RegexRules = &filtered
	}

	validOverrides := make([]FolderYearOverride, 0)
	for _, ov := range cfg.FolderYearOverrides {
		kw := strings.TrimSpace(ov.Keyword)
		if kw == "" {
			kw = strings.TrimSpace(ov.Folder)
		}
		if kw != "" && ov.Year >= 1990 && ov.Year <= 2099 {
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

func (cfg RuleConfig) EffectiveAudioExts() map[string]bool {
	return extSliceToSet(normalizeExtSlice(cfg.MediaExtensions.Audio, DefaultAudioExts()))
}

func (cfg RuleConfig) EffectiveArchiveExts() map[string]bool {
	return extSliceToSet(normalizeExtSlice(cfg.MediaExtensions.Archive, DefaultArchiveExts()))
}

func (cfg RuleConfig) MatchFolderYearOverride(pathStr string) int {
	if len(cfg.FolderYearOverrides) == 0 || pathStr == "" {
		return 0
	}
	lower := strings.ToLower(pathStr)
	for _, ov := range cfg.FolderYearOverrides {
		kw := strings.ToLower(strings.TrimSpace(ov.Keyword))
		if kw != "" && ov.Year >= 1990 && ov.Year <= 2099 && strings.Contains(lower, kw) {
			return ov.Year
		}
	}
	return 0
}

func (cfg RuleConfig) ShouldAutoCleanEmptyDateShells() bool {
	return cfg.AutoCleanEmptyDateShells == nil || *cfg.AutoCleanEmptyDateShells
}

type OutputIndexStats struct {
	OutputRootCID string `json:"output_root_cid"`
	IndexedCount  int    `json:"indexed_count"`
	LastSyncedAt  int64  `json:"last_synced_at"`
}

type OutputIndexSyncRequest struct {
	OutputRootCID string `json:"output_root_cid"`
	Depth         int    `json:"depth"`
	ForceRefresh  *bool  `json:"force_refresh,omitempty"`
}

type OutputIndexSyncResponse struct {
	OutputRootCID string `json:"output_root_cid"`
	ScannedFiles  int    `json:"scanned_files"`
	IndexedSHA1   int    `json:"indexed_sha1"`
	SyncedAt      int64  `json:"synced_at"`
}
