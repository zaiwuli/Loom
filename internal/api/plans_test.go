package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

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
	s := &Server{}
	doc := plan.PlanDocument{
		Version: 1,
		RootCID: "3578717068381390032",
		Items: []plan.PlanItem{
			{FID: "f1", OriginalPath: "demo.mp4", TargetDir: "国产", TargetName: "demo.mp4", Action: "move"},
		},
	}
	_, rootCID, _, _, _, err := s.convertPlanDocToWorkbench(t.Context(), doc, "3578717223914571707")
	if err != nil {
		t.Fatalf("convertPlanDocToWorkbench: %v", err)
	}
	if rootCID != "3578717068381390032" {
		t.Fatalf("expected doc.RootCID to win over workbench default scanCid, got %q", rootCID)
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
