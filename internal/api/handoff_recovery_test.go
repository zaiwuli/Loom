package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/storage"
)

func newHandoffTestServer(t *testing.T) (*Server, *storage.Store, *events.Bus, string) {
	t.Helper()
	dataDir := t.TempDir()
	mediaDir := t.TempDir()
	workDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "loom.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	bus := events.NewBus()
	srv := NewServer(config.Config{
		DataDir:   dataDir,
		DBPath:    dbPath,
		MediaRoot: mediaDir,
		WorkDir:   workDir,
		Version:   "test",
	}, st, bus, fstest.MapFS{"index.html": {Data: []byte("ok")}})
	return srv, st, bus, mediaDir
}

func TestWriteHandoffManifestFileSyncFailureCleansTempAndSkipsEvent(t *testing.T) {
	srv, st, bus, mediaDir := newHandoffTestServer(t)
	ch, unsub := bus.Subscribe()
	defer unsub()

	origSyncFile := handoffSyncFile
	handoffSyncFile = func(*os.File) error {
		return errors.New("injected fsync I/O error")
	}
	t.Cleanup(func() { handoffSyncFile = origSyncFile })

	ctx := context.Background()
	outDir := filepath.Join(mediaDir, "extract-out")
	manifestID := srv.emitLocalHandoffManifest(ctx, 42, "manual", "demo.zip", 1, 1024, "local_7zz", "2026-12-14", extract.Result{
		OutputPath: outDir,
		TotalBytes: 1024,
		Files:      []extract.ExtractedFile{{Path: "movie.mkv", Size: 1024}},
	}, "keep")
	if manifestID != "" {
		t.Fatalf("expected empty manifest ID on file sync failure, got %q", manifestID)
	}

	dir := srv.handoffDir(ctx)
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected failed handoff write to leave no temp or partial manifest files, found %v", names)
	}

	select {
	case ev := <-ch:
		if strings.Contains(string(ev), "handoff.ready") {
			t.Fatalf("must not publish handoff.ready when file sync fails, got %s", string(ev))
		}
	default:
	}

	logs, err := st.ListLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundWarn := false
	for _, l := range logs {
		if l.Topic == "handoff" && l.Level == "warn" && strings.Contains(l.Message, "sync handoff manifest") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected handoff warning log containing sync error, got %+v", logs)
	}
}

func TestWriteHandoffManifestDirSyncFailureReturnsErrorAndSkipsEvent(t *testing.T) {
	srv, st, bus, mediaDir := newHandoffTestServer(t)
	ch, unsub := bus.Subscribe()
	defer unsub()

	origSyncDir := handoffSyncDir
	handoffSyncDir = func(string) error {
		return errors.New("injected parent dir fsync failure")
	}
	t.Cleanup(func() { handoffSyncDir = origSyncDir })

	ctx := context.Background()
	outDir := filepath.Join(mediaDir, "extract-out-2")
	manifestID := srv.emitLocalHandoffManifest(ctx, 43, "manual", "demo2.zip", 1, 2048, "local_7zz", "2026-12-14", extract.Result{
		OutputPath: outDir,
		TotalBytes: 2048,
		Files:      []extract.ExtractedFile{{Path: "movie2.mkv", Size: 2048}},
	}, "keep")
	if manifestID != "" {
		t.Fatalf("expected empty manifest ID when parent dir sync fails, got %q", manifestID)
	}

	select {
	case ev := <-ch:
		if strings.Contains(string(ev), "handoff.ready") {
			t.Fatalf("must not publish handoff.ready when parent dir sync fails, got %s", string(ev))
		}
	default:
	}

	logs, err := st.ListLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundWarn := false
	for _, l := range logs {
		if l.Topic == "handoff" && l.Level == "warn" && strings.Contains(l.Message, "parent dir fsync failure") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected handoff warning log containing dir sync error, got %+v", logs)
	}
}
