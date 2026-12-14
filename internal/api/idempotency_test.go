package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/storage"
)

func TestIdempotencyCacheCoalescesAndPersists(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	const workers = 8
	results := make(chan map[string]any, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup

	cache := &idempCache{}
	start := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			payload, err := cache.Do(context.Background(), "same-key", "same-request", store, func() (map[string]any, error) {
				if calls.Add(1) == 1 {
					close(started)
				}
				<-release
				return map[string]any{"created": 2}, nil
			})
			results <- payload
			errs <- err
		}()
	}
	close(start)
	<-started
	close(release)
	wg.Wait()
	close(results)
	close(errs)
	if calls.Load() != 1 {
		t.Fatalf("request callback ran %d times, want once", calls.Load())
	}
	for err := range errs {
		if err != nil {
			t.Fatalf("coalesced call failed: %v", err)
		}
	}
	for payload := range results {
		if payload["created"] != float64(2) && payload["created"] != 2 {
			t.Fatalf("unexpected coalesced payload: %#v", payload)
		}
	}

	if _, err := cache.Do(context.Background(), "same-key", "different-request", store, func() (map[string]any, error) {
		return nil, errors.New("must not run")
	}); !errors.Is(err, errIdempotencyKeyReuse) {
		t.Fatalf("reused key error = %v, want key-reuse conflict", err)
	}
	if _, err := (&idempCache{}).Do(context.Background(), "same-key", "different-request", store, func() (map[string]any, error) {
		return nil, errors.New("must not run")
	}); !errors.Is(err, errIdempotencyKeyReuse) {
		t.Fatalf("reused key after cache restart error = %v, want key-reuse conflict", err)
	}

	restarted := &idempCache{}
	payload, err := restarted.Do(context.Background(), "same-key", "same-request", store, func() (map[string]any, error) {
		return nil, errors.New("cached request executed again after reload")
	})
	if err != nil || payload["created"] != float64(2) && payload["created"] != 2 {
		t.Fatalf("persisted idempotency response = %#v, %v", payload, err)
	}
}

func TestIdempotencyReservationSurvivesRestartAsInProgress(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	started := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		_, err := (&idempCache{}).Do(context.Background(), "pending-key", "same-request", store, func() (map[string]any, error) {
			close(started)
			<-release
			return map[string]any{"ok": true}, nil
		})
		firstDone <- err
	}()
	<-started
	_, err = (&idempCache{}).Do(context.Background(), "pending-key", "same-request", store, func() (map[string]any, error) {
		return nil, errors.New("must not replay an in-progress side effect")
	})
	if !errors.Is(err, errIdempotencyInProgress) {
		t.Fatalf("pending reservation error = %v, want in-progress", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("original reserved request failed: %v", err)
	}
}

type failCompleteIdempStore struct {
	*storage.Store
	completeErr error
}

func (f *failCompleteIdempStore) CompleteIdempotency(context.Context, string, string, any, int64) error {
	return f.completeErr
}

func TestIdempotencyCrashBeforeCompleteBlocksReplayUntilExpiry(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	ctx := context.Background()
	// Simulate a process crash after ReserveIdempotency committed but before
	// CompleteIdempotency could run.
	_, reserved, err := store.ReserveIdempotency(ctx, "crash-key", "req-hash", time.Now().Add(5*time.Minute).Unix(), 512)
	if err != nil || !reserved {
		t.Fatalf("initial reserve failed: reserved=%v err=%v", reserved, err)
	}

	restarted := &idempCache{}
	_, err = restarted.Do(ctx, "crash-key", "req-hash", store, func() (map[string]any, error) {
		return nil, errors.New("must not replay after crash before completion")
	})
	if !errors.Is(err, errIdempotencyInProgress) {
		t.Fatalf("restarted replay after crash = %v, want errIdempotencyInProgress", err)
	}

	// An expired in_progress reservation should be cleaned up and allowed to run again.
	_, reserved, err = store.ReserveIdempotency(ctx, "expired-crash-key", "req-hash", time.Now().Add(-1*time.Second).Unix(), 512)
	if err != nil || !reserved {
		t.Fatalf("expired seed reserve failed: reserved=%v err=%v", reserved, err)
	}
	payload, err := (&idempCache{}).Do(ctx, "expired-crash-key", "req-hash", store, func() (map[string]any, error) {
		return map[string]any{"recovered": true}, nil
	})
	if err != nil || payload["recovered"] != true {
		t.Fatalf("expected expired reservation to recover, got payload=%#v err=%v", payload, err)
	}
}

func TestIdempotencyCompletePersistenceFailurePreservesInProgressGuard(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	faulty := &failCompleteIdempStore{
		Store:       store,
		completeErr: errors.New("disk I/O error during commit"),
	}
	ctx := context.Background()
	payload, err := (&idempCache{}).doWithStore(ctx, "persist-fail-key", "req-hash", faulty, func() (map[string]any, error) {
		return map[string]any{"submitted": 1}, nil
	})
	if err != nil || payload["submitted"] != 1 {
		t.Fatalf("original request should still return its payload, got payload=%#v err=%v", payload, err)
	}

	// After a restart, the durable row is still in_progress, preventing duplicate submission.
	_, err = (&idempCache{}).Do(ctx, "persist-fail-key", "req-hash", store, func() (map[string]any, error) {
		return nil, errors.New("must not duplicate side effect after completion persistence failure")
	})
	if !errors.Is(err, errIdempotencyInProgress) {
		t.Fatalf("retry after completion persistence failure = %v, want errIdempotencyInProgress", err)
	}

	logs, err := store.ListLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundWarn := false
	for _, l := range logs {
		if l.Topic == "idempotency" && l.Level == "warn" {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected warning log for CompleteIdempotency failure, got logs=%+v", logs)
	}
}

func TestHandleSubmitMagnetsIdempotencyHTTPStatusCodes(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "loom.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := NewServer(config.Config{
		DataDir:   dataDir,
		DBPath:    dbPath,
		MediaRoot: t.TempDir(),
		WorkDir:   t.TempDir(),
		Version:   "test",
	}, st, events.NewBus(), fstest.MapFS{"index.html": {Data: []byte("ok")}})

	ctx := context.Background()
	rawMagnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	keyHex := func(raw string) string {
		s := sha256.Sum256([]byte(raw))
		return hex.EncodeToString(s[:])
	}
	reqHash := keyHex("\x00" + rawMagnet)

	// 1. Completed record -> 200 OK on same body, 409 Conflict on different body.
	doneKey := "idem-done-1"
	if _, reserved, err := st.ReserveIdempotency(ctx, keyHex(doneKey), reqHash, time.Now().Add(5*time.Minute).Unix(), 512); err != nil || !reserved {
		t.Fatalf("seed completed key failed: reserved=%v err=%v", reserved, err)
	}
	if err := st.CompleteIdempotency(ctx, keyHex(doneKey), reqHash, map[string]any{"created": 1, "replayed": true}, time.Now().Add(5*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/magnets", bytes.NewBufferString(`{"text":"`+rawMagnet+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", doneKey)
	rec := httptest.NewRecorder()
	srv.handleSubmitMagnets(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("replayed completed request status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["replayed"] != true {
		t.Fatalf("expected cached response body, got %s", rec.Body.String())
	}

	conflictReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/magnets", bytes.NewBufferString(`{"text":"magnet:?xt=urn:btih:fedcba9876543210fedcba9876543210fedcba98"}`))
	conflictReq.Header.Set("Content-Type", "application/json")
	conflictReq.Header.Set("Idempotency-Key", doneKey)
	conflictRec := httptest.NewRecorder()
	srv.handleSubmitMagnets(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("reused key with different payload status = %d, want 409, body=%s", conflictRec.Code, conflictRec.Body.String())
	}

	// 2. Unfinished in_progress record -> 503 Service Unavailable.
	pendingKey := "idem-pending-1"
	if _, reserved, err := st.ReserveIdempotency(ctx, keyHex(pendingKey), reqHash, time.Now().Add(5*time.Minute).Unix(), 512); err != nil || !reserved {
		t.Fatalf("seed pending key failed: reserved=%v err=%v", reserved, err)
	}
	pendingReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/magnets", bytes.NewBufferString(`{"text":"`+rawMagnet+`"}`))
	pendingReq.Header.Set("Content-Type", "application/json")
	pendingReq.Header.Set("Idempotency-Key", pendingKey)
	pendingRec := httptest.NewRecorder()
	srv.handleSubmitMagnets(pendingRec, pendingReq)
	if pendingRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("in-progress key status = %d, want 503, body=%s", pendingRec.Code, pendingRec.Body.String())
	}
}
