package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/worker"
)

type fakeOfflineSubmitOps struct {
	mu           sync.Mutex
	ensureCalls  []string // "parentCID/name"
	submitCalls  []fakeOfflineSubmitCall
	breadcrumbs  map[string][]p115.PathSegment
	ensureResult map[string]string // "parentCID/name" -> cid
	ensureErr    error
	submitErr    error
	invalidated  []string
}

type fakeOfflineSubmitCall struct {
	Links     []string
	TargetCID string
}

func (f *fakeOfflineSubmitOps) EnsureFolder(_ context.Context, parentCID, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := parentCID + "/" + name
	f.ensureCalls = append(f.ensureCalls, key)
	if f.ensureErr != nil {
		return "", f.ensureErr
	}
	if cid, ok := f.ensureResult[key]; ok {
		return cid, nil
	}
	return "date-" + parentCID + "-" + name, nil
}

func (f *fakeOfflineSubmitOps) SubmitOffline(_ context.Context, links []string, targetCID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitCalls = append(f.submitCalls, fakeOfflineSubmitCall{
		Links:     append([]string(nil), links...),
		TargetCID: targetCID,
	})
	return f.submitErr
}

func (f *fakeOfflineSubmitOps) DirectoryBreadcrumbs(_ context.Context, cid string) ([]p115.PathSegment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if segs, ok := f.breadcrumbs[cid]; ok {
		return segs, nil
	}
	return []p115.PathSegment{{CID: "0", Name: "115 根目录"}, {CID: cid, Name: "普通目录"}}, nil
}

func (f *fakeOfflineSubmitOps) InvalidateDirCache(cids ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invalidated = append(f.invalidated, cids...)
}

func TestSubmitOfflineCreatesDateFolderAndFeedsHandoffAndSorter(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	if err := srv.store.SetJSON(ctx, "p115_config", P115Config{
		HasCookie:    true,
		CloudRootCID: "10",
		OfflineCID:   "100",
		OfflineName:  "离线下载",
	}); err != nil {
		t.Fatalf("seed p115: %v", err)
	}
	srv.reloadP115(ctx)

	fake := &fakeOfflineSubmitOps{
		ensureResult: map[string]string{
			"100/2026-12-16": "2001",
		},
	}
	srv.offlineSubmitOverride = fake
	srv.offlineDateNow = func() time.Time {
		return time.Date(2026, 12, 16, 10, 30, 0, 0, time.Local)
	}
	var gotNotifyCat string
	var gotNotifyMsg notifyMessage
	srv.notifyOverride = func(category string, msg notifyMessage) {
		gotNotifyCat = category
		gotNotifyMsg = msg
	}

	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=DemoPack"
	body, _ := json.Marshal(map[string]any{"text": magnet})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/magnet", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotNotifyCat != "added" || gotNotifyMsg.Title != "已添加离线任务" {
		t.Fatalf("expected added notification, got cat=%q msg=%+v", gotNotifyCat, gotNotifyMsg)
	}
	foundDateField := false
	for _, f := range gotNotifyMsg.Fields {
		if f.Label == "日期目录" && f.Value == "2026-12-16" && f.Code {
			foundDateField = true
		}
	}
	if !foundDateField {
		t.Fatalf("expected 日期目录 code field in offline added notification, got %+v", gotNotifyMsg.Fields)
	}
	if htmlOut := formatTelegramHTML(gotNotifyMsg); !strings.Contains(htmlOut, "📁 日期目录：<code>2026-12-16</code>") {
		t.Fatalf("unexpected formatted offline added notification:\n%s", htmlOut)
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	if resp["target_cid"] != "2001" || resp["date_dir"] != "2026-12-16" {
		t.Fatalf("expected target_cid=2001 date_dir=2026-12-16, got %+v", resp)
	}
	if len(fake.ensureCalls) != 1 || fake.ensureCalls[0] != "100/2026-12-16" {
		t.Fatalf("expected EnsureFolder(100, 2026-12-16), got %v", fake.ensureCalls)
	}
	if len(fake.submitCalls) != 1 || fake.submitCalls[0].TargetCID != "2001" {
		t.Fatalf("expected SubmitOffline to 2001, got %+v", fake.submitCalls)
	}

	tasks, err := srv.store.ListTasks(ctx, 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d err=%v", len(tasks), err)
	}
	if tasks[0].TargetCID != "2001" || tasks[0].Status != "running" || tasks[0].Stage != "offline_poll" {
		t.Fatalf("unexpected task state: %+v", tasks[0])
	}
	if !strings.Contains(tasks[0].Detail, "2026-12-16") {
		t.Fatalf("expected task detail to mention date dir, got %q", tasks[0].Detail)
	}

	// Verify /api/v1/handoff/status reports the active date folder CID in active_offline_cids.
	hRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/api/v1/handoff/status", nil))
	if hRec.Code != http.StatusOK {
		t.Fatalf("handoff status failed: %d %s", hRec.Code, hRec.Body.String())
	}
	var hResp struct {
		P115 struct {
			ActiveOfflineCIDs []string `json:"active_offline_cids"`
		} `json:"p115"`
	}
	if err := json.Unmarshal(hRec.Body.Bytes(), &hResp); err != nil {
		t.Fatalf("decode handoff status: %v", err)
	}
	if len(hResp.P115.ActiveOfflineCIDs) != 1 || hResp.P115.ActiveOfflineCIDs[0] != "2001" {
		t.Fatalf("expected active_offline_cids=[2001], got %v", hResp.P115.ActiveOfflineCIDs)
	}

	// Verify /api/v1/link/tasks resolves a friendly label for the date folder CID.
	sealed, _ := srv.store.SealString("pair-secret-1234")
	_ = srv.saveSorterLinkConfig(ctx, SorterLinkConfig{Enabled: true, SecretSealed: sealed})
	lReq := httptest.NewRequest(http.MethodGet, "/api/v1/link/tasks", nil)
	lReq.Header.Set("X-Link-Secret", "pair-secret-1234")
	lRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(lRec, lReq)
	if lRec.Code != http.StatusOK {
		t.Fatalf("link/tasks failed: %d %s", lRec.Code, lRec.Body.String())
	}
	var lResp struct {
		ActiveLockedCIDs []string `json:"active_locked_cids"`
		Items            []struct {
			TargetCID     string `json:"target_cid"`
			ResolvedLabel string `json:"resolved_label"`
		} `json:"items"`
	}
	if err := json.Unmarshal(lRec.Body.Bytes(), &lResp); err != nil {
		t.Fatalf("decode link/tasks: %v", err)
	}
	if len(lResp.ActiveLockedCIDs) != 1 || lResp.ActiveLockedCIDs[0] != "2001" {
		t.Fatalf("expected active_locked_cids=[2001], got %v", lResp.ActiveLockedCIDs)
	}
	if len(lResp.Items) != 1 || lResp.Items[0].ResolvedLabel != "离线下载/2026-12-16" {
		t.Fatalf("expected resolved_label=离线下载/2026-12-16, got %+v", lResp.Items)
	}
}

func TestSubmitOfflineMultipartAndTelegramUseDateFolder(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	_ = srv.store.SetJSON(ctx, "p115_config", P115Config{HasCookie: true, OfflineCID: "100"})
	srv.reloadP115(ctx)

	fake := &fakeOfflineSubmitOps{
		ensureResult: map[string]string{"100/2026-12-16": "2002"},
	}
	srv.offlineSubmitOverride = fake
	srv.offlineDateNow = func() time.Time {
		return time.Date(2026, 12, 16, 11, 0, 0, 0, time.Local)
	}

	// 1. Multipart upload (.txt link list)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "links.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=MultiA"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/offline/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart import failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(fake.submitCalls) != 1 || fake.submitCalls[0].TargetCID != "2002" {
		t.Fatalf("expected multipart submit to 2002, got %+v", fake.submitCalls)
	}

	// 2. Telegram bot /add command
	reply := srv.handleTelegramBotCommand(ctx, "/add magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb&dn=TgB")
	if !strings.Contains(reply, "2026-12-16") {
		t.Fatalf("expected telegram reply to mention 2026-12-16, got %q", reply)
	}
	if len(fake.submitCalls) != 2 || fake.submitCalls[1].TargetCID != "2002" {
		t.Fatalf("expected telegram submit to 2002, got %+v", fake.submitCalls)
	}
}

func TestSubmitOfflineDateDirDisabledSubmitsDirectlyToBaseCID(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	_ = srv.store.SetJSON(ctx, "p115_config", P115Config{
		HasCookie:      true,
		OfflineCID:     "100",
		OfflineDateDir: boolPtr(false),
	})
	srv.reloadP115(ctx)

	fake := &fakeOfflineSubmitOps{}
	srv.offlineSubmitOverride = fake
	var gotNotifyMsg notifyMessage
	srv.notifyOverride = func(_ string, msg notifyMessage) {
		gotNotifyMsg = msg
	}

	body := `{"text":"magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc&dn=NoDate"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/magnet", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	for _, f := range gotNotifyMsg.Fields {
		if f.Label == "日期目录" {
			t.Fatalf("must not include 日期目录 when offline_date_dir=false, got %+v", gotNotifyMsg.Fields)
		}
	}
	if len(fake.ensureCalls) != 0 {
		t.Fatalf("expected no EnsureFolder call when offline_date_dir=false, got %v", fake.ensureCalls)
	}
	if len(fake.submitCalls) != 1 || fake.submitCalls[0].TargetCID != "100" {
		t.Fatalf("expected direct submit to 100, got %+v", fake.submitCalls)
	}
}

func TestOfflineResumeAndRetryNeverDoubleNestDateFolders(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	_ = srv.store.SetJSON(ctx, "p115_config", P115Config{
		OfflineCID: "100",
	})
	srv.reloadP115(ctx)

	curDay := time.Date(2026, 12, 16, 12, 0, 0, 0, time.Local)
	srv.offlineDateNow = func() time.Time { return curDay }

	// Step 1: Submit while 115 is NOT connected -> task paused with baseCID="100".
	res, err := srv.submitOfflineLinks(ctx, "magnet:?xt=urn:btih:1111111111111111111111111111111111111111&dn=PausedOne", "")
	if err != nil {
		t.Fatalf("submit paused failed: %v", err)
	}
	if res["submitted"] != 0 {
		t.Fatalf("expected 0 submitted without cookie, got %+v", res)
	}
	tasks, _ := srv.store.ListTasks(ctx, 10)
	if len(tasks) != 1 || tasks[0].Status != "paused" || tasks[0].TargetCID != "100" {
		t.Fatalf("expected paused task targeting base 100, got %+v", tasks)
	}
	taskID := tasks[0].ID

	// Step 2: Configure client and resume -> resolves 2026-12-16 ("2001") and updates task.TargetCID.
	fake := &fakeOfflineSubmitOps{
		ensureResult: map[string]string{
			"100/2026-12-16": "2001",
		},
	}
	srv.offlineSubmitOverride = fake

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+strconv.FormatInt(taskID, 10)+"/resume", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("first resume failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(fake.ensureCalls) != 1 || fake.ensureCalls[0] != "100/2026-12-16" {
		t.Fatalf("expected 1 EnsureFolder call on first resume, got %v", fake.ensureCalls)
	}
	if len(fake.submitCalls) != 1 || fake.submitCalls[0].TargetCID != "2001" {
		t.Fatalf("expected SubmitOffline to 2001, got %+v", fake.submitCalls)
	}
	afterResume, _ := srv.store.GetTask(ctx, taskID)
	if afterResume.TargetCID != "2001" {
		t.Fatalf("expected task target_cid updated to 2001, got %q", afterResume.TargetCID)
	}

	// Step 3: Task fails and is resumed on the NEXT day (2026-12-17) -> must NOT nest 2026-12-16/2026-12-17!
	_ = srv.store.UpdateTaskStatus(ctx, taskID, "failed", "offline_poll", "simulated failure")
	curDay = time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local)

	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+strconv.FormatInt(taskID, 10)+"/resume", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second resume failed: %d %s", rec2.Code, rec2.Body.String())
	}
	if len(fake.ensureCalls) != 1 {
		t.Fatalf("must NOT call EnsureFolder again for already-resolved date CID, got %v", fake.ensureCalls)
	}
	if len(fake.submitCalls) != 2 || fake.submitCalls[1].TargetCID != "2001" {
		t.Fatalf("expected second resume to reuse 2001 without nesting, got %+v", fake.submitCalls)
	}

	// Step 4: Batch retry-failed for multiple paused tasks targeting baseCID="100" calls EnsureFolder only ONCE.
	_ = srv.store.UpdateTaskStatus(ctx, taskID, "failed", "offline_poll", "fail again")
	t2, _ := srv.store.CreateTask(ctx, newOfflineTestTask("2222222222222222222222222222222222222222", "100", "paused"))
	t3, _ := srv.store.CreateTask(ctx, newOfflineTestTask("3333333333333333333333333333333333333333", "100", "paused"))
	fake.ensureResult["100/2026-12-17"] = "2002"

	recBatch := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBatch, httptest.NewRequest(http.MethodPost, "/api/v1/tasks/retry-failed", nil))
	if recBatch.Code != http.StatusOK {
		t.Fatalf("retry-failed returned %d: %s", recBatch.Code, recBatch.Body.String())
	}
	if len(fake.ensureCalls) != 2 || fake.ensureCalls[1] != "100/2026-12-17" {
		t.Fatalf("expected EnsureFolder(100, 2026-12-17) called once for both base-100 tasks, got %v", fake.ensureCalls)
	}
	gotT2, _ := srv.store.GetTask(ctx, t2.ID)
	gotT3, _ := srv.store.GetTask(ctx, t3.ID)
	if gotT2.TargetCID != "2002" || gotT3.TargetCID != "2002" {
		t.Fatalf("expected batch retried base tasks updated to 2002, got t2=%q t3=%q", gotT2.TargetCID, gotT3.TargetCID)
	}

	// Step 5: Manually selecting an existing YYYY-MM-DD folder unknown to Loom -> breadcrumb check prevents nesting.
	fake.breadcrumbs = map[string][]p115.PathSegment{
		"999": {
			{CID: "0", Name: "115 根目录"},
			{CID: "100", Name: "离线下载"},
			{CID: "999", Name: "2026-12-15"},
		},
	}
	resManual, err := srv.submitOfflineLinks(ctx, "magnet:?xt=urn:btih:4444444444444444444444444444444444444444&dn=ManualDate", "999")
	if err != nil {
		t.Fatalf("manual date dir submit failed: %v", err)
	}
	if resManual["target_cid"] != "999" || resManual["date_dir"] != "2026-12-15" {
		t.Fatalf("expected manual date dir 999 reused without nesting, got %+v", resManual)
	}
	if len(fake.ensureCalls) != 2 {
		t.Fatalf("expected no EnsureFolder call when user selected an existing YYYY-MM-DD folder, got %v", fake.ensureCalls)
	}
}

func TestSubmitOfflineEnsureFolderFailurePreservesBaseCIDForRetry(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	_ = srv.store.SetJSON(ctx, "p115_config", P115Config{HasCookie: true, OfflineCID: "100"})
	srv.reloadP115(ctx)

	fake := &fakeOfflineSubmitOps{
		ensureErr:    errors.New("temporary 115 glitch"),
		ensureResult: map[string]string{"100/2026-12-16": "2009"},
	}
	srv.offlineSubmitOverride = fake
	srv.offlineDateNow = func() time.Time {
		return time.Date(2026, 12, 16, 15, 0, 0, 0, time.Local)
	}

	_, err := srv.submitOfflineLinks(ctx, "magnet:?xt=urn:btih:5555555555555555555555555555555555555555&dn=RetryMe", "")
	if err != nil {
		t.Fatalf("submitOfflineLinks error: %v", err)
	}
	tasks, _ := srv.store.ListTasks(ctx, 10)
	if len(tasks) != 1 || tasks[0].Status != "failed" || tasks[0].TargetCID != "100" {
		t.Fatalf("expected failed task preserving baseCID=100, got %+v", tasks)
	}
	if len(fake.submitCalls) != 0 {
		t.Fatalf("must not submit offline when EnsureFolder failed, got %+v", fake.submitCalls)
	}

	// Clear error and resume -> should now create date folder and submit to 2009.
	fake.ensureErr = nil
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+strconv.FormatInt(tasks[0].ID, 10)+"/resume", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("resume after transient EnsureFolder error failed: %d %s", rec.Code, rec.Body.String())
	}
	got, _ := srv.store.GetTask(ctx, tasks[0].ID)
	if got.Status != "running" || got.TargetCID != "2009" {
		t.Fatalf("expected running task with target_cid=2009, got %+v", got)
	}
}

func TestSortCloudSubdirsNewestDateFirst(t *testing.T) {
	dirs := []p115.CloudFile{
		{FID: "1", Name: "2026-11-30", IsDir: true},
		{FID: "2", Name: "misc", IsDir: true},
		{FID: "3", Name: "2026-12-16", IsDir: true},
		{FID: "4", Name: "2026-12-15", IsDir: true},
		{FID: "5", Name: "archive", IsDir: true},
	}
	sortCloudSubdirsNewestDateFirst(dirs)
	want := []string{"2026-12-16", "2026-12-15", "2026-11-30", "misc", "archive"}
	for i, w := range want {
		if dirs[i].Name != w {
			t.Fatalf("index %d: got %q, want %q (full=%v)", i, dirs[i].Name, w, dirs)
		}
	}
}

type fakeCloudTreeOps struct {
	mu      sync.Mutex
	pages   map[string][]p115.CloudFile
	visited []string
}

func (f *fakeCloudTreeOps) Files(_ context.Context, cid string, _ int) (p115.FilePage, error) {
	f.mu.Lock()
	f.visited = append(f.visited, cid)
	files := append([]p115.CloudFile(nil), f.pages[cid]...)
	f.mu.Unlock()
	return p115.FilePage{Files: files}, nil
}

func (f *fakeCloudTreeOps) EnsureFolder(_ context.Context, _, name string) (string, error) {
	return "ensured-" + name, nil
}
func (f *fakeCloudTreeOps) BatchMove(_ context.Context, _ string, _ []string, _ string) error {
	return nil
}
func (f *fakeCloudTreeOps) BatchRename(_ context.Context, _ string, _ map[string]string) error {
	return nil
}
func (f *fakeCloudTreeOps) BatchDelete(_ context.Context, _ string, _ []string) error { return nil }

func TestOfflineDateDirDownstreamAutoExtractAndTelegramScan(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	_ = srv.store.SetJSON(ctx, "p115_config", P115Config{
		HasCookie:  true,
		OfflineCID: "100",
	})
	srv.reloadP115(ctx)

	tree := &fakeCloudTreeOps{
		pages: map[string][]p115.CloudFile{
			"100": {
				{FID: "day-old", Name: "2026-12-10", IsDir: true},
				{FID: "day-new", Name: "2026-12-16", IsDir: true},
			},
			"day-old": {},
			"day-new": {
				{FID: "torrent-1", Name: "ReleasePack", IsDir: true},
			},
			"torrent-1": {
				{FID: "nested-sub", Name: "Bonus", IsDir: true},
				{FID: "zip-1", Name: "movie.zip", Pickcode: "pc-movie", Size: 1024 * 1024, IsDir: false},
			},
			"nested-sub": {
				{FID: "zip-2", Name: "extras.zip", Pickcode: "pc-extras", Size: 512 * 1024, IsDir: false},
			},
		},
	}
	srv.linkP115Override = tree
	srv.cloudExtractSubmitter = func(_ context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error) {
		return cloudExtractSubmitResult{
			ExtractID: "ext-" + p.Pickcode,
			SourceURI: buildCloudExtractSourceMeta(p.Pickcode, p.FID, p.SourceCID, "2026-12-16", p.Trigger),
			TargetCID: "out-999",
		}, nil
	}

	// 1. Offline auto-extract chain starts at the date folder CID ("day-new") and discovers archives inside torrent-1 & nested-sub.
	srv.handleOfflineAutoExtract(ctx, worker.TaskItem{
		ID:        1,
		Kind:      "magnet",
		Title:     "ReleasePack",
		TargetCID: "day-new",
	})
	tasks, err := srv.store.ListTasks(ctx, 20)
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	foundPickcodes := map[string]bool{}
	for _, tk := range tasks {
		if tk.Kind == "extract" {
			parts := strings.Split(tk.SourceURI, "|")
			if len(parts) > 0 {
				foundPickcodes[parts[0]] = true
			}
		}
	}
	if !foundPickcodes["pc-movie"] || !foundPickcodes["pc-extras"] {
		t.Fatalf("expected auto-extract to discover archives inside date folder, got tasks=%+v", tasks)
	}

	// 2. Telegram /scan starts from base OfflineCID ("100"), visits newest date folder first, and reaches depth 3 (extras.zip).
	tree.mu.Lock()
	tree.visited = nil
	tree.mu.Unlock()

	summary := srv.telegramExtractScanSummary(ctx)
	if !strings.Contains(summary, "共 2 个压缩包") {
		t.Fatalf("expected telegram /scan to find both archives across date folder depth, got %q", summary)
	}
	tree.mu.Lock()
	visited := append([]string(nil), tree.visited...)
	tree.mu.Unlock()
	if len(visited) < 3 || visited[0] != "100" || visited[1] != "day-new" {
		t.Fatalf("expected newest date folder day-new visited before day-old, got order %v", visited)
	}
}
