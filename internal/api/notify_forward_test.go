package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLinkNotifySendGateAndDispatch(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	var gotCategory string
	var gotMsg notifyMessage
	srv.notifyOverride = func(category string, msg notifyMessage) {
		gotCategory = category
		gotMsg = msg
	}
	sealed, _ := srv.store.SealString("link-secret-1")
	_ = srv.saveSorterLinkConfig(context.Background(), SorterLinkConfig{
		Enabled: true, SorterURL: "http://sorter.example:5657", SecretSealed: sealed,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body := `{"source":"sorter","event":"run_finished","level":"done","title":"整理完成","fields":[{"label":"统计","value":"完成 3"}],"task_id":42,"plan_id":"plan-1","run_id":"run-9"}`
	post := func(secret, ct, payload string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/link/notify-send", strings.NewReader(payload))
		if secret != "" {
			req.Header.Set("X-Link-Secret", secret)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Missing secret -> 401, override not called.
	resp := post("", "application/json", body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", resp.StatusCode)
	}
	if gotCategory != "" {
		t.Fatalf("override must not fire on auth failure")
	}

	// Wrong content type -> 415.
	resp = post("link-secret-1", "text/plain", body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-JSON, got %d", resp.StatusCode)
	}

	// Missing title -> 400.
	resp = post("link-secret-1", "application/json", `{"level":"done"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing title, got %d", resp.StatusCode)
	}

	// Happy path -> 202 and dispatch with appended ID fields.
	resp = post("link-secret-1", "application/json", body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", resp.StatusCode)
	}
	var ack struct {
		OK       bool `json:"ok"`
		Accepted bool `json:"accepted"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ack); err != nil || !ack.OK || !ack.Accepted {
		t.Fatalf("bad ack: %+v err=%v", ack, err)
	}
	if gotCategory != "done" || gotMsg.Title != "整理完成" || gotMsg.Icon != "✅" {
		t.Fatalf("unexpected dispatched message: cat=%q msg=%+v", gotCategory, gotMsg)
	}
	labels := map[string]string{}
	for _, f := range gotMsg.Fields {
		labels[f.Label] = f.Value
	}
	if labels["任务ID"] != "42" || labels["计划ID"] != "plan-1" || labels["运行ID"] != "run-9" || labels["统计"] != "完成 3" {
		t.Fatalf("ID fields not appended correctly: %+v", gotMsg.Fields)
	}

	renderedHTML := formatTelegramHTML(gotMsg)
	for _, want := range []string{
		"✅ <b>整理完成</b>\n\n",
		"📊 统计：完成 3",
		"🏷️ 任务ID：<code>42</code>",
		"🏷️ 计划ID：<code>plan-1</code>",
		"🏷️ 运行ID：<code>run-9</code>",
	} {
		if !strings.Contains(renderedHTML, want) {
			t.Fatalf("forwarded Telegram HTML missing %q:\n%s", want, renderedHTML)
		}
	}
	renderedPlain := plainNotifyText(gotMsg)
	if strings.Contains(renderedPlain, "<b>") || strings.Contains(renderedPlain, "<code>") || strings.Contains(renderedPlain, "🏷️") {
		t.Fatalf("forwarded plain webhook text must remain clean plain text:\n%s", renderedPlain)
	}
}

func TestLinkNotifySendDisabledGate(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	sealed, _ := srv.store.SealString("link-secret-1")
	_ = srv.saveSorterLinkConfig(context.Background(), SorterLinkConfig{Enabled: false, SecretSealed: sealed})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/link/notify-send", strings.NewReader(`{"title":"x"}`))
	req.Header.Set("X-Link-Secret", "link-secret-1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when link disabled, got %d", resp.StatusCode)
	}
}
