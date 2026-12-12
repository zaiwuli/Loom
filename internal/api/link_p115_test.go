package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zaiwuli/Loom/internal/p115"
)

type fakeLinkP115Ops struct {
	filesErr   error
	renameErr  error
	gotRenames map[string]string
	gotPrio    p115.Priority
	hasPrio    bool
	ensureCID  string
	ensureErr  error
}

func (f *fakeLinkP115Ops) Files(ctx context.Context, cid string, offset int) (p115.FilePage, error) {
	f.gotPrio, f.hasPrio = p115.PriorityFromCtx(ctx)
	if f.filesErr != nil {
		return p115.FilePage{}, f.filesErr
	}
	next := offset + 1
	return p115.FilePage{
		Files:       []p115.CloudFile{{FID: "f1", CID: cid, Name: "a.zip", Pickcode: "pc1", SHA1: "abc"}},
		NextOffset:  &next,
		Breadcrumbs: []p115.PathSegment{{CID: "0", Name: "根"}, {CID: cid, Name: "目录"}},
	}, nil
}
func (f *fakeLinkP115Ops) EnsureFolder(ctx context.Context, parentCID, name string) (string, error) {
	if f.ensureErr != nil {
		return "", f.ensureErr
	}
	if f.ensureCID != "" {
		return f.ensureCID, nil
	}
	return "cid-" + name, nil
}
func (f *fakeLinkP115Ops) BatchMove(ctx context.Context, sourceCID string, fids []string, targetCID string) error {
	return nil
}
func (f *fakeLinkP115Ops) BatchRename(ctx context.Context, sourceCID string, renames map[string]string) error {
	f.gotRenames = renames
	return f.renameErr
}
func (f *fakeLinkP115Ops) BatchDelete(ctx context.Context, sourceCID string, fids []string) error {
	return nil
}

func setupLinkP115Server(t *testing.T, fake linkP115Ops) *httptest.Server {
	t.Helper()
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	srv.linkP115Override = fake
	sealed, _ := srv.store.SealString("link-secret-1")
	_ = srv.saveSorterLinkConfig(context.Background(), SorterLinkConfig{
		Enabled: true, SorterURL: "http://sorter.example:5657", SecretSealed: sealed,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func linkP115Req(t *testing.T, method, url, body string, secret string) *http.Response {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req, _ := http.NewRequest(method, url, rdr)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if secret != "" {
		req.Header.Set("X-Link-Secret", secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestLinkP115AuthAndPriority(t *testing.T) {
	fake := &fakeLinkP115Ops{}
	ts := setupLinkP115Server(t, fake)

	// No secret -> 401 (fail-closed even though route is under /link/).
	resp := linkP115Req(t, http.MethodGet, ts.URL+"/api/v1/link/p115/files?cid=100", "", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", resp.StatusCode)
	}

	// Invalid priority -> 400.
	resp = linkP115Req(t, http.MethodGet, ts.URL+"/api/v1/link/p115/files?cid=100&priority=urgent", "", "link-secret-1")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid priority, got %d", resp.StatusCode)
	}

	// Happy path files.
	resp = linkP115Req(t, http.MethodGet, ts.URL+"/api/v1/link/p115/files?cid=100&priority=background", "", "link-secret-1")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 files, got %d", resp.StatusCode)
	}
	var out struct {
		OK         bool `json:"ok"`
		Files      []struct {
			FID  string `json:"fid"`
			Name string `json:"name"`
		} `json:"files"`
		NextOffset  *int `json:"next_offset"`
		Breadcrumbs []struct {
			CID string `json:"cid"`
		} `json:"breadcrumbs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || len(out.Files) != 1 || out.Files[0].FID != "f1" || len(out.Breadcrumbs) != 2 {
		t.Fatalf("unexpected files payload: %+v", out)
	}
	if out.NextOffset == nil || *out.NextOffset != 1 {
		t.Fatalf("expected next_offset=1, got %+v", out.NextOffset)
	}
	if !fake.hasPrio || fake.gotPrio != p115.P2Background {
		t.Fatalf("expected background priority in ctx, got prio=%v has=%v", fake.gotPrio, fake.hasPrio)
	}
}

func TestLinkP115WriteEndpointsAndGate(t *testing.T) {
	fake := &fakeLinkP115Ops{}
	ts := setupLinkP115Server(t, fake)

	// ensure-folder happy path (empty parent defaults to root "0" upstream,
	// fake ignores it).
	resp := linkP115Req(t, http.MethodPost, ts.URL+"/api/v1/link/p115/ensure-folder",
		`{"parent_cid":"0","name":"新目录"}`, "link-secret-1")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 ensure-folder, got %d", resp.StatusCode)
	}
	// move/delete happy paths.
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/link/p115/move", `{"source_cid":"100","fids":["f1"],"target_cid":"200"}`},
		{"/api/v1/link/p115/delete", `{"source_cid":"100","fids":["f1"]}`},
	} {
		resp := linkP115Req(t, http.MethodPost, ts.URL+tc.path, tc.body, "link-secret-1")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", tc.path, resp.StatusCode)
		}
	}
	// Validation: empty fids -> 400.
	resp = linkP115Req(t, http.MethodPost, ts.URL+"/api/v1/link/p115/delete", `{"source_cid":"100","fids":[]}`, "link-secret-1")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 empty fids, got %d", resp.StatusCode)
	}
	// Wrong secret -> 401.
	resp = linkP115Req(t, http.MethodPost, ts.URL+"/api/v1/link/p115/delete", `{"source_cid":"100","fids":["f1"]}`, "wrong-secret")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 wrong secret, got %d", resp.StatusCode)
	}
}

func TestLinkP115DisabledGate(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	srv.linkP115Override = &fakeLinkP115Ops{}
	sealed, _ := srv.store.SealString("link-secret-1")
	_ = srv.saveSorterLinkConfig(context.Background(), SorterLinkConfig{Enabled: false, SecretSealed: sealed})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp := linkP115Req(t, http.MethodGet, ts.URL+"/api/v1/link/p115/files?cid=0", "", "link-secret-1")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when link disabled, got %d", resp.StatusCode)
	}
}

func TestLinkP115RenameAndErrorMapping(t *testing.T) {
	fake := &fakeLinkP115Ops{renameErr: &p115.AdapterError{Code: "REMOTE_CIRCUIT_OPEN", Step: "WAF"}}
	ts := setupLinkP115Server(t, fake)

	// Wrong content type on write -> 415.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/link/p115/rename", strings.NewReader(`{}`))
	req.Header.Set("X-Link-Secret", "link-secret-1")
	req.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-JSON write, got %d", resp.StatusCode)
	}

	// Circuit error -> 429 with preserved code.
	resp = linkP115Req(t, http.MethodPost, ts.URL+"/api/v1/link/p115/rename",
		`{"source_cid":"100","renames":{"f1":"b.zip"}}`, "link-secret-1")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for circuit error, got %d", resp.StatusCode)
	}
	var errOut struct {
		Error struct {
			Code      string `json:"code"`
			Step      string `json:"step"`
			Uncertain bool   `json:"uncertain"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&errOut); err != nil {
		t.Fatal(err)
	}
	if errOut.Error.Code != "REMOTE_CIRCUIT_OPEN" || errOut.Error.Step != "WAF" {
		t.Fatalf("unexpected error payload: %+v", errOut)
	}
	if errOut.Error.Uncertain {
		t.Fatalf("circuit rejection happens before execution: uncertain must be false")
	}
	if fake.gotRenames["f1"] != "b.zip" {
		t.Fatalf("rename not forwarded: %+v", fake.gotRenames)
	}
}

func TestLinkP115NotConnectedAndStatus(t *testing.T) {
	// No fake override and no 115 client configured in newTestServer.
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	sealed, _ := srv.store.SealString("link-secret-1")
	_ = srv.saveSorterLinkConfig(context.Background(), SorterLinkConfig{Enabled: true, SecretSealed: sealed})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp := linkP115Req(t, http.MethodGet, ts.URL+"/api/v1/link/p115/files?cid=0", "", "link-secret-1")
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when 115 not connected, got %d", resp.StatusCode)
	}

	resp = linkP115Req(t, http.MethodGet, ts.URL+"/api/v1/link/p115/status", "", "link-secret-1")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 status, got %d", resp.StatusCode)
	}
	var st struct {
		Connected   bool   `json:"connected"`
		CircuitOpen bool   `json:"circuit_open"`
		Circuit     string `json:"circuit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Connected || st.CircuitOpen || st.Circuit != "closed" {
		t.Fatalf("unexpected status: %+v", st)
	}
}
