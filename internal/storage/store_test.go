package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreSealOpenAndZhijiSecretKey(t *testing.T) {
	hexKey := strings.Repeat("ab", 32) // 64 hex chars = 32 bytes
	t.Setenv("LOOM_SECRET_KEY", "")
	t.Setenv("ZHIJI_SECRET_KEY", hexKey)

	dbPath := filepath.Join(t.TempDir(), "loom.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open with ZHIJI_SECRET_KEY: %v", err)
	}
	defer st.Close()

	sealed, err := st.SealString("my-secret-cookie")
	if err != nil {
		t.Fatalf("SealString: %v", err)
	}
	if sealed == "" || sealed == "my-secret-cookie" {
		t.Fatalf("expected encrypted output, got %q", sealed)
	}
	plain, err := st.OpenString(sealed)
	if err != nil {
		t.Fatalf("OpenString: %v", err)
	}
	if plain != "my-secret-cookie" {
		t.Fatalf("OpenString = %q, want my-secret-cookie", plain)
	}
}

func TestStoreJSONLogsAndTasks(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()

	// KV JSON round-trip
	type sampleCfg struct {
		Name string `json:"name"`
		Port int    `json:"port"`
	}
	if err := st.SetJSON(ctx, "sample_cfg", sampleCfg{Name: "loom", Port: 5656}); err != nil {
		t.Fatalf("SetJSON: %v", err)
	}
	var got sampleCfg
	ok, err := st.GetJSON(ctx, "sample_cfg", &got)
	if err != nil || !ok || got.Name != "loom" || got.Port != 5656 {
		t.Fatalf("GetJSON = (%v, %+v, %v)", ok, got, err)
	}

	// Logs append, list, clear
	for i := 0; i < 3; i++ {
		st.AppendLog(ctx, "system", "info", "entry")
	}
	logs, err := st.ListLogs(ctx, 10)
	if err != nil || len(logs) != 3 {
		t.Fatalf("ListLogs = (%d, %v), want 3", len(logs), err)
	}
	if err := st.ClearLogs(ctx); err != nil {
		t.Fatalf("ClearLogs: %v", err)
	}
	logs, err = st.ListLogs(ctx, 10)
	if err != nil || len(logs) != 0 {
		t.Fatalf("ListLogs after clear = (%d, %v), want 0", len(logs), err)
	}

	// Task create & atomic state transition
	created, err := st.CreateTask(ctx, Task{
		Kind:      "magnet",
		SourceURI: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		Identity:  "0123456789abcdef0123456789abcdef01234567",
		Title:     "demo",
		Status:    "queued",
		Stage:     "offline_submit",
		TargetCID: "0",
	})
	if err != nil || created.ID == 0 {
		t.Fatalf("CreateTask = (%+v, %v)", created, err)
	}
	updated, err := st.TransitionTaskStatus(ctx, created.ID, []string{"queued"}, "running", "offline_poll", "polling")
	if err != nil || !updated {
		t.Fatalf("TransitionTaskStatus queued->running = (%v, %v)", updated, err)
	}
	// Transition from wrong state must return false.
	updated2, err := st.TransitionTaskStatus(ctx, created.ID, []string{"queued"}, "done", "done", "done")
	if err != nil || updated2 {
		t.Fatalf("expected invalid transition to return false, got (%v, %v)", updated2, err)
	}
}
