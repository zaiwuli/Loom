package archive

import (
	"encoding/json"
	"testing"
)

func TestMergeRulePatchCategoriesAndRules(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.Normalize()

	origCatCount := len(cfg.Categories)
	patch := RulePatch{
		Summary: "根据样本补充主播社媒一级分类、杏吧/山鸡关键词与前缀",
		AddCategories: []CategoryRule{
			{
				Name:       "主播与社媒",
				TargetPath: "主播与社媒",
				Mode:       "keyword_sub",
				Priority:   35,
				Keywords:   []string{"抖音", "快手", "直播"},
				SubRules: []AuthorRule{
					{Folder: "推特", Keywords: []string{"推特", "Twitter"}},
				},
			},
		},
		CategoryPatches: []CategoryPatch{
			{
				CategoryName: CatAuthor,
				AddSubRules: []AuthorRule{
					{Folder: "山鸡岁月", Keywords: []string{"山鸡", "山鸡岁月"}},
					{Folder: "杏吧", Keywords: []string{"杏吧"}},
				},
			},
		},
		AddStripPrefixes: []string{"【原档无水印】", "酒店偷拍"},
		AddAdExts:        []string{".mht", ".xlsx"},
		AddAdKeywords:    []string{"博彩广告"},
		AddRegexRules: []RegexRule{
			{Name: "有效正则", Pattern: `^TEST_`, Mode: "strip"},
			{Name: "非法正则应跳过", Pattern: `[unclosed`, Mode: "strip"},
		},
	}

	res := MergeRulePatch(&cfg, patch)
	if res.AddedCategories != 1 {
		t.Fatalf("AddedCategories = %d, want 1", res.AddedCategories)
	}
	if len(cfg.Categories) != origCatCount+1 {
		t.Fatalf("categories len = %d, want %d", len(cfg.Categories), origCatCount+1)
	}
	if res.AddedSubRules < 2 {
		t.Fatalf("AddedSubRules = %d, want >= 2", res.AddedSubRules)
	}
	if res.AddedPrefixes != 1 {
		t.Fatalf("AddedPrefixes = %d, want 1 (酒店偷拍 already existed)", res.AddedPrefixes)
	}
	if res.AddedRegexes != 1 {
		t.Fatalf("AddedRegexes = %d, want 1 (invalid regex must be skipped)", res.AddedRegexes)
	}

	// Applying the exact same patch a second time must be idempotent (0 new additions).
	res2 := MergeRulePatch(&cfg, patch)
	if res2.AddedCategories != 0 || res2.AddedSubRules != 0 || res2.AddedKeywords != 0 || res2.AddedPrefixes != 0 || res2.AddedRegexes != 0 {
		t.Fatalf("second merge should be idempotent, got %+v", res2)
	}
}

func TestExtractSeriesKeyAndGuardrails(t *testing.T) {
	prefixes := []string{"【重磅】", "新片推荐"}

	k1, f1 := ExtractSeriesKey("www.98T.la@威猛先生合集一  (3).mp4", prefixes)
	k2, f2 := ExtractSeriesKey("www.98T.la@威猛先生合集一  (29).mp4", prefixes)
	if k1 == "" || k1 != k2 || f1 != "威猛先生合集一" || f2 != "威猛先生合集一" {
		t.Fatalf("expected matching series key for 威猛先生合集一, got (%q,%q) vs (%q,%q)", k1, f1, k2, f2)
	}

	k3, f3 := ExtractSeriesKey("www.98T.la@HSODA-132.mp4", prefixes)
	k4, f4 := ExtractSeriesKey("www.98T.la@hsoda-069.mp4", prefixes)
	if k3 == "" || k3 != k4 {
		t.Fatalf("expected case-insensitive match for HSODA/hsoda, got (%q,%q) vs (%q,%q)", k3, f3, k4, f4)
	}

	k5, f5 := ExtractSeriesKey("www.98T.la@_重磅_原创大神_#石先生_露脸约啪福利_来源方式_自购_资源日期_2024-2026_9.mp4", prefixes)
	if k5 == "" || f5 != "石先生" {
		t.Fatalf("expected #石先生 extraction, got (%q, %q)", k5, f5)
	}

	// Guardrails: must return empty for pure numbers, Telegram IDs, and generic words.
	for _, bad := range []string{
		"www.98T.la@1(3).mp4",
		"[email\u00a0protected]@5_6339302957879660403.mp4",
		"[email\u00a0protected]@完整版(1).mp4",
	} {
		if bk, bf := ExtractSeriesKey(bad, prefixes); bk != "" || bf != "" {
			t.Fatalf("ExtractSeriesKey(%q) should be rejected by guardrail, got (%q, %q)", bad, bk, bf)
		}
	}
}

func TestRulePatchUnmarshalStringRegexAndAuthorShorthand(t *testing.T) {
	raw := `{
		"summary": "AI string regex shorthand",
		"category_patches": [
			{
				"category_name": "大神约拍与私拍泄密",
				"add_sub_rules": ["乐橙", {"folder": "杏吧", "keywords": ["杏吧"]}]
			}
		],
		"add_regex_rules": [
			"^苹果原相机\\d+@+",
			{"name": "别名正则", "regex": "^www\\.demo\\.cc@"},
			{"id": "keep_disabled", "name": "保留禁用态", "pattern": "^foo_", "enabled": false}
		]
	}`
	var patch RulePatch
	if err := json.Unmarshal([]byte(raw), &patch); err != nil {
		t.Fatalf("json.Unmarshal RulePatch failed: %v", err)
	}
	if len(patch.AddRegexRules) != 3 {
		t.Fatalf("AddRegexRules len = %d, want 3", len(patch.AddRegexRules))
	}
	if patch.AddRegexRules[0].Pattern != `^苹果原相机\d+@+` || patch.AddRegexRules[0].Mode != "strip" || !patch.AddRegexRules[0].Enabled {
		t.Fatalf("unexpected string RegexRule: %+v", patch.AddRegexRules[0])
	}
	if patch.AddRegexRules[1].Pattern != `^www\.demo\.cc@` || patch.AddRegexRules[1].Name != "别名正则" {
		t.Fatalf("unexpected regex-alias RegexRule: %+v", patch.AddRegexRules[1])
	}
	if patch.AddRegexRules[2].Enabled {
		t.Fatalf("explicit enabled:false must be preserved on object RegexRule: %+v", patch.AddRegexRules[2])
	}
	if len(patch.CategoryPatches) != 1 || len(patch.CategoryPatches[0].AddSubRules) != 2 {
		t.Fatalf("unexpected category patches: %+v", patch.CategoryPatches)
	}
	if sr := patch.CategoryPatches[0].AddSubRules[0]; sr.Folder != "乐橙" || len(sr.Keywords) != 1 || sr.Keywords[0] != "乐橙" {
		t.Fatalf("unexpected shorthand AuthorRule: %+v", sr)
	}

	cfg := DefaultRuleConfig()
	res := MergeRulePatch(&cfg, patch)
	if res.AddedRegexes != 3 {
		t.Fatalf("AddedRegexes = %d, want 3", res.AddedRegexes)
	}
}
