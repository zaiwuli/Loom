package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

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
