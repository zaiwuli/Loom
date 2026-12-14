package api

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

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
