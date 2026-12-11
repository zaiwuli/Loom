package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zaiwuli/Loom/internal/storage"
	"github.com/zaiwuli/Loom/internal/worker"
)

func TestSorterLinkPairTasksSortedAndNotify(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	srv.allowLoopbackLinks = true
	ctx := context.Background()

	// Seed one running cloud task (creates lock), one completed cloud extract task, and one local-only task.
	tRunning, _ := srv.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: "cloud|1|2",
		Title:     "running-archive.zip",
		Status:    "running",
		Stage:     "extract_poll",
		TargetCID: "2001",
	})
	tDone, _ := srv.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: "cloud|3|4",
		Title:     "done-archive.rar",
		Status:    "done",
		Stage:     "done",
		TargetCID: "2002",
	})
	_, _ = srv.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: "/media/local.zip",
		Title:     "local-only.zip",
		Status:    "done",
		Stage:     "local_extract",
		TargetCID: "0",
	})

	loomTS := httptest.NewServer(srv.Handler())
	defer loomTS.Close()

	// Mock Loom Sorter receiver
	notifyCh := make(chan map[string]any, 2)
	sorterMux := http.NewServeMux()
	sorterMux.HandleFunc("POST /api/v1/link/handshake", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Link-Secret") != "shared-code-99" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":             true,
			"service":        "loom-sorter",
			"version":        "1.0.0",
			"cd2_connected":  true,
			"on_notify_mode": "queue_only",
		})
	})
	sorterMux.HandleFunc("POST /api/v1/link/notify", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Link-Secret") != "shared-code-99" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		notifyCh <- payload
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "accepted": true})
	})
	sorterTS := httptest.NewServer(sorterMux)
	defer sorterTS.Close()

	// 1. Pair Loom -> Sorter
	pairReq, _ := json.Marshal(map[string]any{
		"sorter_url":             sorterTS.URL,
		"self_url":               loomTS.URL,
		"secret":                 "shared-code-99",
		"notify_on_extract_done": true,
		"notify_on_offline_done": false,
	})
	resp, err := http.Post(loomTS.URL+"/api/v1/settings/sorter-link/pair", "application/json", bytes.NewReader(pairReq))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("pair failed: err=%v resp=%v", err, resp)
	}
	var pairRes map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&pairRes)
	resp.Body.Close()
	if pairRes["ok"] != true || pairRes["cd2_connected"] != true {
		t.Fatalf("unexpected pair response: %+v", pairRes)
	}

	// 2. Verify /api/v1/health exposes sorter_linked and sorter_url
	resp, err = http.Get(loomTS.URL + "/api/v1/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("health failed: err=%v", err)
	}
	var healthRes map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&healthRes)
	resp.Body.Close()
	if healthRes["sorter_linked"] != true || healthRes["sorter_url"] != sorterTS.URL {
		t.Fatalf("unexpected health fields: %+v", healthRes)
	}

	// 3. Verify /api/v1/link/tasks enforces secret and returns cloud tasks + active locks
	resp, _ = http.Get(loomTS.URL + "/api/v1/link/tasks")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, loomTS.URL+"/api/v1/link/tasks", nil)
	req.Header.Set("X-Link-Secret", "shared-code-99")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("link/tasks failed: err=%v", err)
	}
	var linkTasks struct {
		OK               bool     `json:"ok"`
		ActiveLockedCIDs []string `json:"active_locked_cids"`
		Items            []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&linkTasks)
	resp.Body.Close()
	if !linkTasks.OK || len(linkTasks.Items) != 2 {
		t.Fatalf("expected 2 cloud tasks (excluding local-only), got %+v", linkTasks)
	}
	if len(linkTasks.ActiveLockedCIDs) != 1 || linkTasks.ActiveLockedCIDs[0] != "2001" {
		t.Fatalf("expected active lock 2001, got %+v", linkTasks.ActiveLockedCIDs)
	}

	// 4. Mark task sorted via /api/v1/link/task-sorted and verify /api/v1/tasks reflects sorter_sorted=true
	sortedBody, _ := json.Marshal(map[string]any{"task_id": tDone.ID, "plan_id": "plan-xyz"})
	req, _ = http.NewRequest(http.MethodPost, loomTS.URL+"/api/v1/link/task-sorted", bytes.NewReader(sortedBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Link-Secret", "shared-code-99")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("task-sorted failed: err=%v status=%v", err, resp.StatusCode)
	}
	resp.Body.Close()

	resp, _ = http.Get(loomTS.URL + "/api/v1/tasks")
	var uiTasks struct {
		Items []struct {
			ID           int64 `json:"id"`
			SorterSorted bool  `json:"sorter_sorted"`
		} `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&uiTasks)
	resp.Body.Close()
	foundSorted := false
	for _, it := range uiTasks.Items {
		if it.ID == tDone.ID && it.SorterSorted {
			foundSorted = true
		}
	}
	if !foundSorted {
		t.Fatalf("expected task #%d to have sorter_sorted=true, got %+v", tDone.ID, uiTasks.Items)
	}

	// 5. Simulate cloud extract completion event and verify async HTTP notify reaches Sorter
	srv.onPollerTaskEvent(ctx, worker.TaskItem{
		ID:        tRunning.ID,
		Kind:      "extract",
		Title:     tRunning.Title,
		TargetCID: tRunning.TargetCID,
	}, "done", "115 云端解压完成")

	select {
	case got := <-notifyCh:
		if got["event"] != "task_done" || got["title"] != "running-archive.zip" || got["target_cid"] != "2001" {
			t.Fatalf("unexpected notify payload: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for notifySorterTaskDone HTTP POST")
	}
}
