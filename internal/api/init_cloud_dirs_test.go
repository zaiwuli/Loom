package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInitCloudDirsRepointsToNewRoot(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	if err := srv.store.SetJSON(ctx, "p115_config", P115Config{
		HasCookie:     true,
		CloudRootCID:  "100",
		CloudRootName: "旧根目录",
		OfflineCID:    "111",
		OfflineName:   "离线下载",
	}); err != nil {
		t.Fatalf("seed p115: %v", err)
	}
	srv.reloadP115(ctx)
	srv.linkP115Override = &fakeLinkP115Ops{}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/p115/init-dirs", strings.NewReader(`{"root_cid":"200","root_name":"新根目录"}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	srv.mu.RLock()
	gotRoot, gotRootName, gotOffline := srv.p115.CloudRootCID, srv.p115.CloudRootName, srv.p115.OfflineCID
	srv.mu.RUnlock()
	if gotRoot != "200" || gotRootName != "新根目录" || gotOffline != "cid-离线下载" {
		t.Fatalf("unexpected p115 after init: root=%q name=%q offline=%q", gotRoot, gotRootName, gotOffline)
	}

	var persisted P115Config
	ok, err := srv.store.GetJSON(ctx, "p115_config", &persisted)
	if err != nil || !ok {
		t.Fatalf("read persisted p115: ok=%v err=%v", ok, err)
	}
	if persisted.CloudRootCID != "200" || persisted.CloudRootName != "新根目录" {
		t.Fatalf("expected persisted root 200/新根目录, got %+v", persisted)
	}

	uc := srv.loadUnpackConfig(ctx)
	if uc.ExtractOutputCID != "cid-解压输出" || uc.OriginalArchiveCID != "cid-原包留存" {
		t.Fatalf("expected init to repoint unpack dirs, got %+v", uc)
	}
}
