package p115

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestRenameUsesBatchRename pins the p115client-canonical rename endpoint:
// POST /files/batch_rename with files_new_name[{fid}]=newName (instead of the
// legacy /files/edit {fid,name} pair, which p115client's fs_edit docs do not
// list as a rename path).
func TestRenameUsesBatchRename(t *testing.T) {
	var gotPath, gotName string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := r.ParseForm(); err == nil {
			gotName = r.Form.Get("files_new_name[fid42]")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"state": true})
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1; CID=x; SEID=y", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	if err := c.Rename(t.Context(), "100", "fid42", "new-name.zip"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/files/batch_rename" {
		t.Fatalf("expected /files/batch_rename, got %q", gotPath)
	}
	if gotName != "new-name.zip" {
		t.Fatalf("expected files_new_name[fid42]=new-name.zip, got %q", gotName)
	}
}

// TestBatchRenameRetries990009 verifies the busy-code retry ported from
// Loom Sorter's client: a first 990009 response is retried and then succeeds.
func TestBatchRenameRetries990009(t *testing.T) {
	oldBackoff := batchRetryBackoff
	batchRetryBackoff = 0
	defer func() { batchRetryBackoff = oldBackoff }()
	calls := 0
	var lastForm map[string]string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if err := r.ParseForm(); err == nil {
			lastForm = map[string]string{
				"a": r.Form.Get("files_new_name[f1]"),
				"b": r.Form.Get("files_new_name[f2]"),
			}
		}
		if calls == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"state": false, "errno": "990009", "error": "busy"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"state": true})
	}))
	defer ts.Close()

	c, err := NewClient("UID=12345_A1_1; CID=x; SEID=y", NewGovernor(100))
	if err != nil {
		t.Fatal(err)
	}
	c.webAPIBase = ts.URL
	c.minInterval = 0

	if err := c.BatchRename(t.Context(), "100", map[string]string{"f1": "a.zip", "f2": "b.zip"}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 attempts (retry after 990009), got %d", calls)
	}
	if lastForm["a"] != "a.zip" || lastForm["b"] != "b.zip" {
		t.Fatalf("unexpected rename form: %+v", lastForm)
	}
}
