package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/plan"
	"github.com/zaiwuli/Loom/internal/storage"
)

func TestIsDeletableGitPlanFile(t *testing.T) {
	allowed := []string{
		"plans/20261208_plan.loom.plan",
		"plans/sample.json",
		"trees/loom_123_20261208.loom.tree",
		"trees/export.txt",
		"trees/meta.json",
	}
	for _, p := range allowed {
		if !isDeletableGitPlanFile(p, "plans", "trees") {
			t.Fatalf("expected %q to be deletable", p)
		}
	}

	blocked := []string{
		"PROMPT.md",
		"README.md",
		"codec.py",
		"plans/.gitkeep",
		"trees/.gitkeep",
		"plans/README.md",
		"trees/script.py",
		"../plans/a.loom.plan",
		"other/a.loom.plan",
		"",
	}
	for _, p := range blocked {
		if isDeletableGitPlanFile(p, "plans", "trees") {
			t.Fatalf("expected %q to be blocked from deletion", p)
		}
	}
}

func TestGitPlanConfigAutoCleanAndDeleteValidation(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	s := &Server{store: st}

	// Save auto_clean_after_exec + token
	putBody := []byte(`{"repo":"zaiwuli/loom-plans","branch":"main","plans_dir":"plans","trees_dir":"trees","auto_clean_after_exec":true,"token":"ghp_test_token"}`)
	rec := httptest.NewRecorder()
	s.handlePutGitPlan(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/gitplan", bytes.NewReader(putBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT gitplan status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.handleGetGitPlan(rec, httptest.NewRequest(http.MethodGet, "/api/v1/settings/gitplan", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET gitplan status=%d", rec.Code)
	}
	var got GitPlanConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !got.AutoCleanAfterExec || !got.HasToken || got.Token != "" {
		t.Fatalf("unexpected gitplan config: %+v", got)
	}

	// Reject deleting protected files like PROMPT.md or .gitkeep
	delRec := httptest.NewRecorder()
	s.handleGitDelete(delRec, httptest.NewRequest(http.MethodPost, "/api/v1/plans/git-delete", bytes.NewReader([]byte(`{"paths":["PROMPT.md"]}`))))
	if delRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for PROMPT.md, got %d body=%s", delRec.Code, delRec.Body.String())
	}

	delRec2 := httptest.NewRecorder()
	s.handleGitDelete(delRec2, httptest.NewRequest(http.MethodPost, "/api/v1/plans/git-delete", bytes.NewReader([]byte(`{"paths":["plans/.gitkeep"]}`))))
	if delRec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for plans/.gitkeep, got %d body=%s", delRec2.Code, delRec2.Body.String())
	}
}

func TestGitPlanProxyFallbackAndOverride(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	s := &Server{store: st}

	// Configure Telegram proxy
	if err := st.SetJSON(t.Context(), "telegram_config", TelegramConfig{
		Enabled:  true,
		ProxyURL: "http://192.168.31.2:7890",
	}); err != nil {
		t.Fatalf("save telegram_config: %v", err)
	}

	// 1. Blank Git proxy inherits Telegram proxy automatically.
	cfg, _ := s.loadGitPlanConfig(t.Context())
	if cfg.EffectiveProxyURL != "http://192.168.31.2:7890" {
		t.Fatalf("expected inherited proxy http://192.168.31.2:7890, got %q", cfg.EffectiveProxyURL)
	}

	// 2. Explicit Git proxy overrides Telegram proxy.
	rec := httptest.NewRecorder()
	s.handlePutGitPlan(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/gitplan", bytes.NewReader([]byte(`{"repo":"zaiwuli/loom-plans","proxy_url":"socks5://127.0.0.1:1080"}`))))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT gitplan proxy status=%d body=%s", rec.Code, rec.Body.String())
	}
	cfg, _ = s.loadGitPlanConfig(t.Context())
	if cfg.ProxyURL != "socks5://127.0.0.1:1080" || cfg.EffectiveProxyURL != "socks5://127.0.0.1:1080" {
		t.Fatalf("expected explicit proxy override, got %+v", cfg)
	}

	// 3. "direct" forces direct connection without inheriting Telegram proxy.
	rec = httptest.NewRecorder()
	s.handlePutGitPlan(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/gitplan", bytes.NewReader([]byte(`{"repo":"zaiwuli/loom-plans","proxy_url":"direct"}`))))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT gitplan direct status=%d body=%s", rec.Code, rec.Body.String())
	}
	cfg, _ = s.loadGitPlanConfig(t.Context())
	if cfg.EffectiveProxyURL != "" {
		t.Fatalf("expected empty effective proxy for direct, got %q", cfg.EffectiveProxyURL)
	}

	// 4. Invalid scheme rejected with 400.
	rec = httptest.NewRecorder()
	s.handlePutGitPlan(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings/gitplan", bytes.NewReader([]byte(`{"repo":"zaiwuli/loom-plans","proxy_url":"ftp://127.0.0.1:21"}`))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid proxy scheme, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestConvertPlanPrefersDocRootCID(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	s := &Server{store: st}

	doc := plan.PlanDocument{
		Version: 1,
		RootCID: "3578717068381390032",
		Items: []plan.PlanItem{
			{FID: "f1", OriginalPath: "demo.mp4", TargetDir: "国产", TargetName: "demo.mp4", Action: "move"},
			{FID: "", OriginalPath: "123/离线下载/clip.mp4", TargetDir: "国产", TargetName: "clip.mp4", Action: "move"},
		},
	}
	items, rootCID, _, _, unmatched, deferred, cached, err := s.convertPlanDocToWorkbench(t.Context(), doc, "3578717223914571707")
	if err != nil {
		t.Fatalf("convertPlanDocToWorkbench: %v", err)
	}
	if rootCID != "3578717068381390032" {
		t.Fatalf("expected doc.RootCID to win over workbench default scanCid, got %q", rootCID)
	}
	if cached || unmatched != 0 || deferred != 1 || !items[1].DeferredFID || !items[1].Selected {
		t.Fatalf("expected instant preview deferred FID without cache, got unmatched=%d deferred=%d cached=%v item=%+v", unmatched, deferred, cached, items[1])
	}

	// Populate local L0 SQLite path index cache and verify instant cache-backed FID binding (0 115 requests).
	s.savePlanPathIndex(t.Context(), &planPathIndex{
		RootCID:      rootCID,
		Method:       "search_recursive",
		Complete:     true,
		RootChildren: map[string]bool{"离线下载": true},
		Entries: map[string]planPathEntry{
			"离线下载/clip.mp4": {FID: "fid_clip_99", ParentCID: "cid_off", Size: 4096},
		},
	})
	items2, _, _, _, unmatched2, deferred2, cached2, err := s.convertPlanDocToWorkbench(t.Context(), doc, "")
	if err != nil {
		t.Fatalf("convertPlanDocToWorkbench cached: %v", err)
	}
	if !cached2 || unmatched2 != 0 || deferred2 != 0 || items2[1].FID != "fid_clip_99" || items2[1].SourceCID != "cid_off" || items2[1].DeferredFID {
		t.Fatalf("expected cached instant bind, got cached=%v unmatched=%d deferred=%d item=%+v", cached2, unmatched2, deferred2, items2[1])
	}
}

func TestIsSameHostHeaderReverseProxyAndPWA(t *testing.T) {
	// Reverse proxy with X-Forwarded-Host matching Origin
	req := httptest.NewRequest(http.MethodGet, "http://192.168.31.2:5656/api/v1/tasks", nil)
	req.Host = "192.168.31.2:5656"
	req.Header.Set("X-Forwarded-Host", "loom.example.com")
	req.Header.Set("Origin", "https://loom.example.com")
	if !isSameHostHeader(req) {
		t.Fatal("expected X-Forwarded-Host match to pass")
	}

	// Browser same-origin fetch with stripped Referer but Sec-Fetch-Site: same-origin
	req2 := httptest.NewRequest(http.MethodGet, "http://192.168.31.2:5656/api/v1/tasks", nil)
	req2.Header.Set("Sec-Fetch-Site", "same-origin")
	if !isSameHostHeader(req2) {
		t.Fatal("expected Sec-Fetch-Site: same-origin without Origin to pass")
	}

	// Plain external curl without Referer/Origin/Sec-Fetch-Site must fail
	req3 := httptest.NewRequest(http.MethodGet, "http://192.168.31.2:5656/api/v1/tasks", nil)
	if isSameHostHeader(req3) {
		t.Fatal("expected bare external request to be rejected")
	}
}

func TestNormalizeGitHubRepo(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"zaiwuli/loom-plans", "zaiwuli/loom-plans", false},
		{"https://github.com/zaiwuli/loom-plans.git", "zaiwuli/loom-plans", false},
		{"https://github.com/zaiwuli/loom-plans/", "zaiwuli/loom-plans", false},
		{"", "", false},
		{"https://gitlab.com/zaiwuli/loom-plans", "", true},
		{"zaiwuli/loom-plans/extra", "", true},
		{"not-a-repo", "", true},
	}
	for _, tc := range cases {
		got, err := normalizeGitHubRepo(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("normalizeGitHubRepo(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Fatalf("normalizeGitHubRepo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolvePlanPathsOn115DeepAndWrapperStrip(t *testing.T) {
	tree := map[string][]p115.CloudFile{
		"cid_123": {
			{FID: "cid_off", Name: "离线下载", IsDir: true},
			{FID: "cid_ext", Name: "解压输出", IsDir: true},
			{FID: "cid_unused", Name: "无关目录", IsDir: true},
		},
		"cid_off": {
			{FID: "cid_2026", Name: "2026年", IsDir: true},
		},
		"cid_2026": {
			{FID: "cid_10", Name: "2026-10", IsDir: true},
		},
		"cid_10": {
			{FID: "cid_23", Name: "2026-10-23", IsDir: true},
		},
		"cid_23": {
			{FID: "dir_bundle", Name: "原子目录A", IsDir: true},
			{FID: "file_vid", Name: "测试视频.mp4", IsDir: false, Size: 2048},
		},
		"cid_ext": {
			{FID: "file_ext", Name: "解压片.mkv", IsDir: false, Size: 4096},
		},
	}

	visited := make(map[string]int)
	listDir := func(_ context.Context, cid string) ([]p115.CloudFile, error) {
		visited[cid]++
		return tree[cid], nil
	}

	origPaths := []string{
		"123/离线下载/2026年/2026-10/2026-10-23/原子目录A",
		"123/离线下载/2026年/2026-10/2026-10-23/测试视频.mp4",
		"123/解压输出/解压片.mkv",
	}

	p2f, p2s, p2p, truncated, _, err := resolvePlanPathsOn115(t.Context(), listDir, "cid_123", origPaths)
	if err != nil {
		t.Fatalf("resolvePlanPathsOn115: %v", err)
	}
	if truncated {
		t.Fatalf("expected truncated=false")
	}
	if p2f[origPaths[0]] != "dir_bundle" || p2p[origPaths[0]] != "cid_23" {
		t.Fatalf("deep dir mismatch: fid=%q parent=%q", p2f[origPaths[0]], p2p[origPaths[0]])
	}
	if p2f[origPaths[1]] != "file_vid" || p2s[origPaths[1]] != 2048 || p2p[origPaths[1]] != "cid_23" {
		t.Fatalf("deep file mismatch: fid=%q size=%d parent=%q", p2f[origPaths[1]], p2s[origPaths[1]], p2p[origPaths[1]])
	}
	if p2f[origPaths[2]] != "file_ext" || p2p[origPaths[2]] != "cid_ext" {
		t.Fatalf("second branch mismatch: fid=%q parent=%q", p2f[origPaths[2]], p2p[origPaths[2]])
	}
	if visited["cid_unused"] != 0 {
		t.Fatalf("expected unrelated dir cid_unused not to be listed, got %d calls", visited["cid_unused"])
	}
}

func TestDetectPlanWrapperPrefix(t *testing.T) {
	rootChildren := map[string]bool{"离线下载": true, "解压输出": true}
	if got := detectPlanWrapperPrefix([]string{"123/离线下载/a.mp4", "123/解压输出/b.mp4"}, rootChildren); got != "123/" {
		t.Fatalf("single wrapper = %q, want 123/", got)
	}
	if got := detectPlanWrapperPrefix([]string{"根目录/123/离线下载/a.mp4"}, rootChildren); got != "根目录/123/" {
		t.Fatalf("double wrapper = %q, want 根目录/123/", got)
	}
	if got := detectPlanWrapperPrefix([]string{"离线下载/a.mp4"}, rootChildren); got != "" {
		t.Fatalf("no wrapper = %q, want empty", got)
	}
	if got := detectPlanWrapperPrefix([]string{"别的目录/不存在/a.mp4"}, rootChildren); got != "" {
		t.Fatalf("unrelated path must not strip, got %q", got)
	}
}

type fakePlanIndexFetcher struct {
	dirs      map[string][]p115.CloudFile
	folders   []p115.SearchFolderItem
	searchErr error
	recFiles  []p115.CloudFile
	listCalls map[string]int
}

func (f *fakePlanIndexFetcher) ListDir(_ context.Context, cid string) ([]p115.CloudFile, int, error) {
	if f.listCalls == nil {
		f.listCalls = make(map[string]int)
	}
	f.listCalls[cid]++
	return f.dirs[cid], 1, nil
}

func (f *fakePlanIndexFetcher) SearchFolders(_ context.Context, _ string, _ int, _ int) (p115.SearchFolderPage, error) {
	if f.searchErr != nil {
		return p115.SearchFolderPage{}, f.searchErr
	}
	return p115.SearchFolderPage{Folders: f.folders, TotalCount: len(f.folders)}, nil
}

func (f *fakePlanIndexFetcher) FilesRecursive(_ context.Context, _ string, _ int) (p115.FilePage, error) {
	return p115.FilePage{Files: f.recFiles}, nil
}

func TestResolvePlanItemsBulkSearchAndCache(t *testing.T) {
	fetcher := &fakePlanIndexFetcher{
		dirs: map[string][]p115.CloudFile{
			"cid_123": {
				{FID: "cid_off", Name: "离线下载", IsDir: true},
				{FID: "cid_ext", Name: "解压输出", IsDir: true},
			},
		},
		folders: []p115.SearchFolderItem{
			{CID: "cid_off", ParentCID: "cid_123", Name: "离线下载"},
			{CID: "cid_2026", ParentCID: "cid_off", Name: "2026年"},
			{CID: "cid_10", ParentCID: "cid_2026", Name: "2026-10"},
			{CID: "cid_23", ParentCID: "cid_10", Name: "2026-10-23"},
			{CID: "dir_atomic", ParentCID: "cid_23", Name: "原子目录A"},
			{CID: "cid_ext", ParentCID: "cid_123", Name: "解压输出"},
		},
		recFiles: []p115.CloudFile{
			{FID: "file_deep", CID: "cid_23", Name: "深层视频.mp4", Size: 8192},
			{FID: "file_ext", CID: "cid_ext", Name: "解压片.mkv", Size: 4096},
		},
	}

	paths := []string{
		"123/离线下载/2026年/2026-10/2026-10-23/原子目录A",
		"123/离线下载/2026年/2026-10/2026-10-23/深层视频.mp4",
		"123/解压输出/解压片.mkv",
	}

	idx, res, err := resolvePlanItemsWithFetcher(t.Context(), fetcher, nil, "cid_123", paths, nil, false)
	if err != nil {
		t.Fatalf("resolvePlanItemsWithFetcher: %v", err)
	}
	// Only 3 total API calls: 1 root ListDir + 1 SearchFolders + 1 FilesRecursive!
	if res.Method != "search_recursive" || res.APICalls != 3 || !res.Complete || res.MatchedCount != 3 {
		t.Fatalf("unexpected L1 bulk resolve result: %+v", res)
	}
	if res.Resolved[paths[0]].FID != "dir_atomic" || res.Resolved[paths[0]].ParentCID != "cid_23" {
		t.Fatalf("atomic dir mismatch: %+v", res.Resolved[paths[0]])
	}
	if res.Resolved[paths[1]].FID != "file_deep" || res.Resolved[paths[1]].Size != 8192 {
		t.Fatalf("deep file mismatch: %+v", res.Resolved[paths[1]])
	}

	// Second call using the cached index must make 0 API calls.
	_, res2, err := resolvePlanItemsWithFetcher(t.Context(), fetcher, idx, "cid_123", paths, nil, false)
	if err != nil {
		t.Fatalf("cached resolve failed: %v", err)
	}
	if !res2.FromCache || res2.APICalls != 0 || res2.MatchedCount != 3 {
		t.Fatalf("expected 0-call cache hit, got %+v", res2)
	}
}

func TestResolvePlanItemsAutoFallbackOnSearchFailure(t *testing.T) {
	fetcher := &fakePlanIndexFetcher{
		searchErr: errors.New("search disabled"),
		dirs: map[string][]p115.CloudFile{
			"cid_123": {
				{FID: "cid_off", Name: "离线下载", IsDir: true},
				{FID: "cid_other", Name: "无关目录", IsDir: true},
			},
			"cid_off": {
				{FID: "cid_day", Name: "2026-10-23", IsDir: true},
			},
			"cid_day": {
				{FID: "file_1", Name: "片1.mp4", Size: 1024},
			},
		},
	}

	allPaths := []string{
		"123/离线下载/2026-10-23/片1.mp4",
		"123/无关目录/深层/片2.mp4",
	}
	prioPaths := []string{"123/离线下载/2026-10-23/片1.mp4"}

	idx, res, err := resolvePlanItemsWithFetcher(t.Context(), fetcher, nil, "cid_123", allPaths, prioPaths, false)
	if err != nil {
		t.Fatalf("fallback resolve failed: %v", err)
	}
	if res.Method != "targeted_fallback" || res.Resolved[prioPaths[0]].FID != "file_1" {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
	if fetcher.listCalls["cid_other"] != 0 {
		t.Fatalf("fallback must only list priority batch dirs, got %d calls to cid_other", fetcher.listCalls["cid_other"])
	}

	// Verify SQLite cache compression round-trip + invalidation on moved FID.
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{store: st}
	s.savePlanPathIndex(t.Context(), idx)
	loaded, ok := s.loadPlanPathIndex(t.Context(), "cid_123")
	if !ok || loaded.Entries["离线下载/2026-10-23/片1.mp4"].FID != "file_1" {
		t.Fatalf("SQLite cache roundtrip failed: ok=%v entries=%+v", ok, loaded)
	}
	s.invalidatePlanPathIndexPaths(t.Context(), "cid_123", map[string]bool{"file_1": true})
	loaded2, ok := s.loadPlanPathIndex(t.Context(), "cid_123")
	if !ok || loaded2.Entries["离线下载/2026-10-23/片1.mp4"].FID != "" {
		t.Fatalf("expected moved FID to be invalidated from cache, got %+v", loaded2.Entries)
	}
}

func TestMatchCategoryHotelCamNoShellYearBorrow(t *testing.T) {
	cfg := archive.DefaultRuleConfig()
	cfg.Normalize()

	// 1. "11-22流出酒店偷拍" inside outer download folder "2026-12-09/":
	//    Must NOT be hijacked by generic "流出" -> 私拍泄密, AND must NOT borrow outer year 2026!
	cat, subdir, act, review := matchCategory(
		"www.98T.la@11-22流出酒店偷拍❤️红内裤眼镜小伙.mp4",
		"2026-12-09/www.98T.la@11-22流出酒店偷拍❤️红内裤眼镜小伙.mp4",
		"", 300*1024*1024, false, cfg, nil,
	)
	if cat != archive.CatHotel || subdir != "酒店偷拍/未标注日期/仅标注月日_无年份" || act != "move" || !review {
		t.Fatalf("got (%q, %q, %q, %v), want (酒店偷拍, 酒店偷拍/未标注日期/仅标注月日_无年份, move, true)", cat, subdir, act, review)
	}

	// 2. Explicit FolderYearOverride MUST still assign year cleanly.
	cfg.FolderYearOverrides = []archive.FolderYearOverride{{Keyword: "2026人工确认", Year: 2026}}
	cat2, subdir2, _, review2 := matchCategory(
		"www.98T.la@11-22流出酒店偷拍❤️红内裤眼镜小伙.mp4",
		"2026人工确认/www.98T.la@11-22流出酒店偷拍❤️红内裤眼镜小伙.mp4",
		"", 300*1024*1024, false, cfg, nil,
	)
	if cat2 != archive.CatHotel || subdir2 != "酒店偷拍/2026年/2026-11" || review2 {
		t.Fatalf("explicit year override got (%q, %q, review=%v), want (酒店偷拍, 酒店偷拍/2026年/2026-11, false)", cat2, subdir2, review2)
	}

	// 3. Named author + 酒店偷拍 still routes to the named author rule.
	cfg.Categories[2].SubRules = append(cfg.Categories[2].SubRules, archive.AuthorRule{Folder: "乐橙", Keywords: []string{"乐橙"}})
	cat3, subdir3, _, _ := matchCategory(
		"www.98T.la@1-2流出乐橙酒店偷拍.mp4",
		"2026-12-09/www.98T.la@1-2流出乐橙酒店偷拍.mp4",
		"", 300*1024*1024, false, cfg, nil,
	)
	if cat3 != archive.CatAuthor || subdir3 != "大神约拍与私拍泄密/乐橙" {
		t.Fatalf("named author got (%q, %q), want (大神约拍与私拍泄密, 大神约拍与私拍泄密/乐橙)", cat3, subdir3)
	}
}

func TestHandleMarkTaskOrganized(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	s := &Server{store: st, bus: events.NewBus()}

	doneTask, err := st.CreateTask(t.Context(), storage.Task{
		Kind:      "extract",
		Title:     "云端解压：demo.zip",
		Status:    "done",
		Stage:     "done",
		Detail:    "云端解压完成",
		TargetCID: "3580023465454863623",
	})
	if err != nil {
		t.Fatalf("CreateTask done: %v", err)
	}
	runningTask, err := st.CreateTask(t.Context(), storage.Task{
		Kind:   "magnet",
		Title:  "运行中任务",
		Status: "running",
		Stage:  "offline_poll",
	})
	if err != nil {
		t.Fatalf("CreateTask running: %v", err)
	}

	// 1. Mark done task as organized -> stage becomes "archived"
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/1/mark-organized", bytes.NewReader([]byte(`{"archived_count":2}`)))
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	s.handleMarkTaskOrganized(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("mark-organized status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, err := st.GetTask(t.Context(), doneTask.ID)
	if err != nil || got == nil || got.Stage != "archived" || got.Status != "done" {
		t.Fatalf("expected stage=archived status=done, got %+v err=%v", got, err)
	}

	// 2. Idempotent second call succeeds without duplicating detail note
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/1/mark-organized", bytes.NewReader([]byte(`{"archived_count":2}`)))
	req2.SetPathValue("id", "1")
	rec2 := httptest.NewRecorder()
	s.handleMarkTaskOrganized(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("idempotent mark-organized status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	// 3. Running task cannot be marked organized -> 409
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/2/mark-organized", nil)
	req3.SetPathValue("id", "2")
	rec3 := httptest.NewRecorder()
	s.handleMarkTaskOrganized(rec3, req3)
	if rec3.Code != http.StatusConflict {
		t.Fatalf("expected 409 for running task #%d, got %d body=%s", runningTask.ID, rec3.Code, rec3.Body.String())
	}
}

func TestCIDFolderYearOverrideInSnapshot(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	cfg := archive.DefaultRuleConfig()
	cfg.FolderYearOverrides = []archive.FolderYearOverride{
		{Keyword: "3580023465454863623", Year: 2026}, // numeric keyword auto-normalizes into CID
	}
	if err := st.SaveRules(t.Context(), cfg); err != nil {
		t.Fatalf("SaveRules: %v", err)
	}
	loaded, err := st.LoadRules(t.Context())
	if err != nil || len(loaded.FolderYearOverrides) != 1 || loaded.FolderYearOverrides[0].CID != "3580023465454863623" {
		t.Fatalf("expected normalized CID override, got %+v err=%v", loaded.FolderYearOverrides, err)
	}

	s := &Server{store: st}
	snap := WorkbenchSnapshot{
		SourceCID: "3578717223914571707",
		DirNodes: map[string]SnapshotDirNode{
			"3580023465454863623": {CID: "3580023465454863623", ParentCID: "3578717223914571707", Name: "待定2026"},
			"3580099999999999999": {CID: "3580099999999999999", ParentCID: "3580023465454863623", Name: "子目录"},
			"3580011111111111111": {CID: "3580011111111111111", ParentCID: "3578717223914571707", Name: "其他目录"},
		},
		Entries: []SnapshotRawEntry{
			{
				FID:       "f_nested_undated",
				ParentCID: "3580099999999999999", // nested child under overridden CID 3580023465454863623
				Name:      "www.98T.la@11-22流出酒店偷拍❤️测试.mp4",
				OrigPath:  "待定2026/子目录/www.98T.la@11-22流出酒店偷拍❤️测试.mp4",
				Size:      300 * 1024 * 1024,
			},
			{
				FID:       "f_has_own_year",
				ParentCID: "3580023465454863623", // own year 2024 must NOT be overwritten by 2026
				Name:      "www.98T.la@2024-05-01酒店偷拍旧作.mp4",
				OrigPath:  "待定2026/www.98T.la@2024-05-01酒店偷拍旧作.mp4",
				Size:      300 * 1024 * 1024,
			},
			{
				FID:       "f_other_dir",
				ParentCID: "3580011111111111111", // unrelated CID -> stays undated month-day
				Name:      "www.98T.la@11-22流出酒店偷拍❤️未定年.mp4",
				OrigPath:  "其他目录/www.98T.la@11-22流出酒店偷拍❤️未定年.mp4",
				Size:      300 * 1024 * 1024,
			},
		},
	}

	items, err := s.computeItemsFromSnapshot(t.Context(), snap)
	if err != nil {
		t.Fatalf("computeItemsFromSnapshot: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	if items[0].ProposedName != "2026-11-22 流出测试.mp4" || items[0].TargetSubdir != "酒店偷拍/2026年/2026-11" {
		t.Fatalf("CID override nested item mismatch: name=%q dir=%q", items[0].ProposedName, items[0].TargetSubdir)
	}
	if items[1].ProposedName != "2024-05-01 旧作.mp4" || items[1].TargetSubdir != "酒店偷拍/2024年/2024-05" {
		t.Fatalf("own-year item must keep 2024: name=%q dir=%q", items[1].ProposedName, items[1].TargetSubdir)
	}
	if items[2].ProposedName != "11-22 流出未定年.mp4" || items[2].TargetSubdir != "酒店偷拍/未标注日期/仅标注月日_无年份" {
		t.Fatalf("unrelated CID item mismatch: name=%q dir=%q", items[2].ProposedName, items[2].TargetSubdir)
	}
}

func TestEmptyFolderDetectedInSnapshot(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{store: st}
	snap := WorkbenchSnapshot{
		SourceCID: "3578717223914571707",
		Entries: []SnapshotRawEntry{
			{
				FID:       "dir_empty_1",
				ParentCID: "3578717223914571707",
				IsDir:     true,
				Name:      "历史空壳目录",
				OrigPath:  "历史空壳目录",
				EmptyDir:  true,
			},
		},
	}
	items, err := s.computeItemsFromSnapshot(t.Context(), snap)
	if err != nil {
		t.Fatalf("computeItemsFromSnapshot: %v", err)
	}
	if len(items) != 1 || items[0].ActionType != "trash" || items[0].Category != archive.CatCleanup || items[0].TargetSubdir != "待清理/空文件夹" {
		t.Fatalf("expected empty dir marked as trash/待清理/空文件夹, got %+v", items)
	}
}

func TestEnrichTreeExportYearOverridesEmptyDirsAndDuplicates(t *testing.T) {
	// 1. Year override CID -> relative path resolution (subdir prioritized ahead of root)
	rulesSnap := archive.DefaultRuleConfig()
	rulesSnap.FolderYearOverrides = []archive.FolderYearOverride{
		{CID: "cid_root", Year: 2025},
		{CID: "cid_sub_2026", Year: 2026},
		{CID: "cid_outside", Year: 2024},
	}
	dirPaths := map[string][]string{
		"cid_root":     {"123"},
		"cid_sub_2026": {"123", "待整理2026"},
		"cid_outside":  {"其他库", "旧片"},
	}
	rootPath, overrides := resolveYearOverridesForExport(
		t.Context(),
		func(_ context.Context, cid string) ([]string, error) { return dirPaths[cid], nil },
		"cid_root",
		&rulesSnap,
	)
	if rootPath != "123" {
		t.Fatalf("rootPath = %q, want 123", rootPath)
	}
	if len(overrides) != 2 {
		t.Fatalf("expected 2 active overrides (outside excluded), got %+v", overrides)
	}
	if overrides[0].Scope != "subdir" || overrides[0].RelPath != "待整理2026" || overrides[0].Year != 2026 {
		t.Fatalf("expected subdir override first, got %+v", overrides[0])
	}
	if overrides[1].Scope != "root" || overrides[1].RelPath != "" || overrides[1].Year != 2025 {
		t.Fatalf("expected root override second, got %+v", overrides[1])
	}

	// 2. Empty directory detection (ignores non-empty, protected system dirs, and today's date dir)
	nodes := []plan.TreeNode{
		{Path: "离线下载", IsDir: true},
		{Path: "2026-12-09", IsDir: true},
		{Path: "2026-10-13", IsDir: true},
		{Path: "待整理2026", IsDir: true},
		{Path: "待整理2026/空子目录", IsDir: true},
		{Path: "待整理2026/a.mp4", IsDir: false, FID: "f1"},
		{Path: "待整理2026/dup/a_copy.mp4", IsDir: false, FID: "f2"},
		{Path: "待整理2026/in_lib.mp4", IsDir: false, FID: "f3"},
	}
	emptyDirs := detectEmptyDirsInTree(nodes, "2026-12-09")
	if len(emptyDirs) != 2 || emptyDirs[0] != "2026-10-13" || emptyDirs[1] != "待整理2026/空子目录" {
		t.Fatalf("unexpected emptyDirs: %+v", emptyDirs)
	}

	// 3. SHA1 duplicate detection (intra-tree + cross output library)
	outIdx := OutputSHA1Index{
		Entries: map[string]string{
			"sha_lib": "归档旧片.mp4",
		},
	}
	dups := collectTreeDuplicates(
		t.Context(),
		func(_ context.Context, _ int) (p115.FilePage, error) {
			return p115.FilePage{
				Files: []p115.CloudFile{
					{FID: "f1", Name: "a.mp4", SHA1: "sha_dup", Size: 2048},
					{FID: "f2", Name: "a_copy.mp4", SHA1: "sha_dup", Size: 2048},
					{FID: "f3", Name: "in_lib.mp4", SHA1: "sha_lib", Size: 4096},
				},
			}, nil
		},
		nodes,
		outIdx,
		nil,
	)
	if len(dups) != 2 {
		t.Fatalf("expected 2 duplicate groups, got %+v", dups)
	}
	if dups[0].SHA1 != "sha_lib" || dups[0].ExistsInLib != "归档旧片.mp4" || len(dups[0].Paths) != 1 || dups[0].Paths[0] != "待整理2026/in_lib.mp4" {
		t.Fatalf("unexpected lib duplicate group: %+v", dups[0])
	}
	if dups[1].SHA1 != "sha_dup" || len(dups[1].Paths) != 2 {
		t.Fatalf("unexpected intra-tree duplicate group: %+v", dups[1])
	}
}
