package p115

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientCIDVerificationAndCircuitBreaker(t *testing.T) {
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/files":
			cid := r.URL.Query().Get("cid")
			if cid == "999" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"state": true,
					"path":  []map[string]any{{"cid": "0"}},
					"data":  []any{},
				})
				return
			}
			if cid == "401" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"state": false,
					"errno": "99",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": true,
				"count": 1,
				"path":  []map[string]any{{"cid": "0"}, {"cid": cid}},
				"data":  []map[string]any{{"fid": "f1", "n": "pack.rar", "s": 1024, "pc": "pc1", "sha": "ABC"}},
			})
		}
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1; CID=x; SEID=y", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	page, err := c.Files(t.Context(), "100", 0)
	if err != nil || len(page.Files) != 1 || page.Files[0].SHA1 != "abc" {
		t.Fatalf("unexpected page: %+v err=%v", page, err)
	}
	if _, err := c.Files(t.Context(), "999", 0); err == nil {
		t.Fatalf("expected CID_NOT_VERIFIED")
	}
	if _, err := c.Files(t.Context(), "401", 0); err == nil {
		t.Fatalf("expected AUTH_OR_CHALLENGE_REQUIRED")
	}
	beforeCalls := calls
	if _, err := c.Files(t.Context(), "100", 0); err == nil {
		t.Fatalf("expected REMOTE_CIRCUIT_OPEN")
	}
	if calls != beforeCalls {
		t.Fatalf("circuit breaker should block remote call")
	}
	c.gov.ResetCircuit()
	if _, err := c.Files(t.Context(), "100", 0); err != nil {
		t.Fatalf("after reset expected success, got %v", err)
	}
}

func TestOfflineSnapshotCacheAndBatchSubmit(t *testing.T) {
	listCalls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("ac") {
		case "space":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": true, "sign": "sig123", "time": time.Now().Unix()})
		case "add_task_urls":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": true, "result": []map[string]any{{"state": true}}})
		case "task_lists":
			listCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": true,
				"tasks": []map[string]any{
					{"info_hash": "ABCD", "name": "test.zip", "status": 2, "wp_path_id": "200"},
				},
			})
		}
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.lixianBase = ts.URL
	c.minInterval = 0

	if err := c.SubmitOffline(t.Context(), []string{"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"}, "200"); err != nil {
		t.Fatalf("SubmitOffline: %v", err)
	}
	s1, err := c.OfflineSnapshot(t.Context())
	if err != nil || len(s1) != 1 || s1[0].Status != "success" {
		t.Fatalf("snapshot1: %+v err=%v", s1, err)
	}
	_, err = c.OfflineSnapshot(t.Context())
	if err != nil || listCalls != 1 {
		t.Fatalf("expected cached snapshot (listCalls=1), got %d err=%v", listCalls, err)
	}
}

func TestClientLargeNumericCIDPrecision(t *testing.T) {
	const bigCID = "2948172635481928374"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Return 19-digit CID as an unquoted JSON number (exact 115 upstream behavior).
		_, _ = w.Write([]byte(`{"state":true,"count":0,"path":[{"cid":0},{"cid":2948172635481928374}],"data":[]}`))
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	parts, err := c.DirectoryPath(t.Context(), bigCID)
	if err != nil {
		t.Fatalf("DirectoryPath failed on 19-digit numeric CID: %v", err)
	}
	if len(parts) != 2 || parts[1] != bigCID {
		t.Fatalf("CID precision corrupted: got %v want [%s]", parts, bigCID)
	}
}

func TestClientNatsortFallbackOn20130827(t *testing.T) {
	const targetCID = "3123456789012345975"
	natsortHit := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files" {
			_, _ = w.Write([]byte(`{"state":false,"errNo":20130827,"error":"natural sort"}`))
			return
		}
		if r.URL.Path == "/natsort/files.php" {
			natsortHit = true
			_, _ = w.Write([]byte(`{"state":true,"count":1,"cid":3123456789012345975,"path":[{"cid":0},{"cid":3123456789012345975}],"data":[{"fid":"f1","n":"demo.rar","s":2048,"pc":"pc1"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.natsortBase = ts.URL
	c.minInterval = 0

	page, err := c.Files(t.Context(), targetCID, 0)
	if err != nil || !natsortHit || len(page.Files) != 1 || page.Files[0].Name != "demo.rar" {
		t.Fatalf("expected natsort fallback success, hit=%v page=%+v err=%v", natsortHit, page, err)
	}
}

func TestStartExtractUsesExtractListAndAddExtractFile(t *testing.T) {
	var gotFiles, gotDirs []string
	var gotPaths, gotToPID string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/files/extract_info":
			if r.URL.Query().Get("paths") != "文件" || r.URL.Query().Get("page_count") != "999" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"state":true,"data":{"list":[{"file_name":"a.mp4","file_category":1},{"file_name":"sub","file_category":0}]}}`))
		case "/files/add_extract_file":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				gotFiles = r.PostForm["extract_file[]"]
				gotDirs = r.PostForm["extract_dir[]"]
				gotPaths = r.PostForm.Get("paths")
				gotToPID = r.PostForm.Get("to_pid")
				_, _ = w.Write([]byte(`{"state":true,"data":{"extract_id":"ext_999"}}`))
			} else {
				_, _ = w.Write([]byte(`{"state":true,"data":{"extract_status":1,"percent":100}}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	extID, err := c.StartExtract(t.Context(), "pc_demo", "out_cid_1")
	if err != nil || extID != "ext_999" {
		t.Fatalf("StartExtract unexpected: id=%s err=%v", extID, err)
	}
	if gotPaths != "文件" || gotToPID != "out_cid_1" || len(gotFiles) != 1 || gotFiles[0] != "a.mp4" || len(gotDirs) != 1 || gotDirs[0] != "sub" {
		t.Fatalf("unexpected add_extract_file form: paths=%q to_pid=%q files=%v dirs=%v", gotPaths, gotToPID, gotFiles, gotDirs)
	}
	st, err := c.ExtractStatus(t.Context(), extID)
	if err != nil || st != "success" {
		t.Fatalf("ExtractStatus unexpected: st=%s err=%v", st, err)
	}

	// Verify M115Encode produces valid 128-byte RSA PKCS#1 v1.5 block(s) base64-encoded.
	key, err := GenerateM115Key()
	if err != nil {
		t.Fatal(err)
	}
	enc := M115Encode([]byte(`{"pickcode":"pc_demo"}`), key)
	if len(enc) < 160 {
		t.Fatalf("unexpected M115Encode output length: %d", len(enc))
	}
}

func TestClientDirectoryBreadcrumbs(t *testing.T) {
	const bigCID = "2948172635481928374"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"state":true,"count":0,"path":[{"cid":0,"name":"根目录"},{"cid":2948172635481928374,"name":"媒体库"}],"data":[]}`))
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	segs, err := c.DirectoryBreadcrumbs(t.Context(), bigCID)
	if err != nil {
		t.Fatalf("DirectoryBreadcrumbs failed: %v", err)
	}
	if len(segs) != 2 || segs[1].CID != bigCID || segs[1].Name != "媒体库" {
		t.Fatalf("unexpected breadcrumbs: %+v", segs)
	}
}

func TestClientHTMLWAFTripsCircuitBreaker(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>请完成安全验证 captcha</body></html>"))
	}))
	defer ts.Close()

	gov := NewGovernor(100)
	c, err := NewClient("UID=12345_A1_1", gov)
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	_, err = c.Files(t.Context(), "0", 0)
	if !IsFatalRiskError(err) {
		t.Fatalf("expected fatal risk error for HTML WAF page, got %v", err)
	}
	if cerr := gov.CircuitErr(time.Now()); cerr == nil {
		t.Fatal("expected governor circuit to be open after HTML WAF page")
	}
}

func TestClientNatsortCacheAndInlineBreadcrumbs(t *testing.T) {
	const targetCID = "9876543210987654321"
	webCalls := 0
	natsortCalls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files" {
			webCalls++
			_, _ = w.Write([]byte(`{"state":false,"errNo":20130827,"error":"natural sort"}`))
			return
		}
		if r.URL.Path == "/natsort/files.php" {
			natsortCalls++
			_, _ = w.Write([]byte(`{"state":true,"count":0,"path":[{"cid":0,"name":"根目录"},{"cid":9876543210987654321,"name":"合集"}],"data":[]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.natsortBase = ts.URL
	c.minInterval = 0

	page1, err := c.Files(t.Context(), targetCID, 0)
	if err != nil {
		t.Fatalf("first Files call failed: %v", err)
	}
	if len(page1.Breadcrumbs) != 2 || page1.Breadcrumbs[1].Name != "合集" {
		t.Fatalf("expected inline breadcrumbs from Files, got %+v", page1.Breadcrumbs)
	}
	// Second call with different offset should go straight to natsort without hitting /files again
	_, err = c.Files(t.Context(), targetCID, 100)
	if err != nil {
		t.Fatalf("second Files call failed: %v", err)
	}
	if webCalls != 1 || natsortCalls != 2 {
		t.Fatalf("expected webCalls=1 natsortCalls=2 (cached natsort), got web=%d natsort=%d", webCalls, natsortCalls)
	}
}

func TestClientWritesAreStrictlySingleFlight(t *testing.T) {
	var inFlight int32
	var maxOverlap int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt32(&inFlight, 1)
		if cur > atomic.LoadInt32(&maxOverlap) {
			atomic.StoreInt32(&maxOverlap, cur)
		}
		time.Sleep(40 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		_, _ = w.Write([]byte(`{"state":true}`))
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.gov.hourlyLimit != 600 {
		t.Fatalf("expected default governor hourlyLimit=600, got %d", c.gov.hourlyLimit)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.BatchRename(t.Context(), "0", map[string]string{"1": "a.mp4"})
		}()
	}
	wg.Wait()
	if atomic.LoadInt32(&maxOverlap) > 1 {
		t.Fatalf("expected strictly single-flight writes (maxOverlap=1), got %d", maxOverlap)
	}
}

func TestExportDirStartStatusAndDownload(t *testing.T) {
	var statusCalls int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/files/export_dir" && r.Method == http.MethodPost:
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse form: %v", err)
			}
			if r.Form.Get("file_ids") != "998877" || r.Form.Get("target") != "U_1_0" {
				t.Errorf("unexpected export_dir form: %v", r.Form)
			}
			_, _ = w.Write([]byte(`{"state":true,"data":{"export_id":556677}}`))
		case r.URL.Path == "/files/export_dir" && r.Method == http.MethodGet:
			if r.URL.Query().Get("export_id") != "556677" {
				t.Errorf("unexpected export_id query: %s", r.URL.RawQuery)
			}
			n := atomic.AddInt32(&statusCalls, 1)
			if n == 1 {
				_, _ = w.Write([]byte(`{"state":true,"data":{}}`))
				return
			}
			_, _ = w.Write([]byte(`{"state":true,"data":{"export_id":"556677","file_id":"112233","file_name":"目录树.txt","pick_code":"pc_tree_1"}}`))
		case r.URL.Path == "/dl/tree.txt":
			_, _ = w.Write([]byte("|——待整理\r\n|  |——测试.mkv"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	exportID, err := c.ExportDirStart(t.Context(), "998877", 0)
	if err != nil || exportID != "556677" {
		t.Fatalf("ExportDirStart failed: id=%q err=%v", exportID, err)
	}
	st1, err := c.ExportDirStatus(t.Context(), exportID)
	if err != nil || st1.Done {
		t.Fatalf("expected first poll running, got %+v err=%v", st1, err)
	}
	st2, err := c.ExportDirStatus(t.Context(), exportID)
	if err != nil || !st2.Done || st2.FileID != "112233" || st2.PickCode != "pc_tree_1" {
		t.Fatalf("expected second poll done, got %+v err=%v", st2, err)
	}
	raw, err := c.DownloadFileBytes(t.Context(), DownloadInfo{URL: ts.URL + "/dl/tree.txt"}, 1024*1024)
	if err != nil || string(raw) != "|——待整理\r\n|  |——测试.mkv" {
		t.Fatalf("DownloadFileBytes failed: raw=%q err=%v", string(raw), err)
	}
}

func TestSearchFolders(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/files/search" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("cid") != "3576444501838792228" || q.Get("fc") != "1" {
			t.Errorf("unexpected search query: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{
			"state": true,
			"count": 2,
			"data": [
				{"cid": "dir_1", "pid": "3576444501838792228", "n": "离线下载"},
				{"cid": "dir_2", "pid": "dir_1", "n": "2026年"},
				{"fid": "file_should_skip", "cid": "dir_2", "n": "skip.mp4"}
			]
		}`))
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	page, err := c.SearchFolders(t.Context(), "3576444501838792228", 0, 10000)
	if err != nil {
		t.Fatalf("SearchFolders failed: %v", err)
	}
	if len(page.Folders) != 2 || page.TotalCount != 2 {
		t.Fatalf("unexpected search folders: %+v", page)
	}
	if page.Folders[0].CID != "dir_1" || page.Folders[0].ParentCID != "3576444501838792228" || page.Folders[1].CID != "dir_2" || page.Folders[1].ParentCID != "dir_1" {
		t.Fatalf("unexpected folder links: %+v", page.Folders)
	}
}
