package worker

import (
	"context"
	"testing"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/p115"
)

type memTaskStore struct {
	tasks     []TaskItem
	logs      []string
	listCalls int
}

func (m *memTaskStore) ListActiveOfflineTasks(ctx context.Context) ([]TaskItem, error) {
	m.listCalls++
	out := make([]TaskItem, 0)
	for _, t := range m.tasks {
		if t.Status == "running" && t.Stage == "offline_poll" && t.Identity != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *memTaskStore) TransitionTaskStatus(ctx context.Context, id int64, allowedFrom []string, status, stage, detail string) (bool, error) {
	for i := range m.tasks {
		if m.tasks[i].ID != id {
			continue
		}
		for _, a := range allowedFrom {
			if m.tasks[i].Status == a {
				m.tasks[i].Status = status
				m.tasks[i].Stage = stage
				return true, nil
			}
		}
	}
	return false, nil
}

func (m *memTaskStore) AppendLog(ctx context.Context, topic, level, msg string) {
	m.logs = append(m.logs, msg)
}

type fakeOfflineClient struct {
	calls int
	snap  []p115.OfflineTask
}

func (f *fakeOfflineClient) OfflineSnapshot(ctx context.Context) ([]p115.OfflineTask, error) {
	f.calls++
	return f.snap, nil
}

func (f *fakeOfflineClient) ExtractStatus(ctx context.Context, remoteID string) (string, error) {
	return "success", nil
}

func TestPollerRunPollsImmediatelyOnStart(t *testing.T) {
	st := &memTaskStore{}
	fc := &fakeOfflineClient{}
	p := NewPoller(st, events.NewBus(), nil, func() OfflineClient { return fc }, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.Start(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && st.listCalls == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if st.listCalls == 0 {
		t.Fatal("expected an immediate poll pass on Start, but ListActiveOfflineTasks was never called")
	}
}

func TestPollerSkipsWhenNoActiveTasks(t *testing.T) {
	st := &memTaskStore{tasks: []TaskItem{{ID: 1, Status: "done", Stage: "done", Identity: "abc"}}}
	fc := &fakeOfflineClient{}
	p := NewPoller(st, events.NewBus(), nil, func() OfflineClient { return fc }, 0)
	if n := p.PollOnce(context.Background()); n != 0 || fc.calls != 0 {
		t.Fatalf("expected 0 updates and 0 API calls when idle, got updates=%d calls=%d", n, fc.calls)
	}
}

func TestPollerTransitionsSuccessAndFailed(t *testing.T) {
	st := &memTaskStore{tasks: []TaskItem{
		{ID: 1, Title: "Movie A", Status: "running", Stage: "offline_poll", Identity: "AAA111"},
		{ID: 2, Title: "Dead Link", Status: "running", Stage: "offline_poll", Identity: "bbb222"},
	}}
	fc := &fakeOfflineClient{snap: []p115.OfflineTask{
		{InfoHash: "aaa111", Name: "Movie.A.mkv", Status: "success"},
		{InfoHash: "BBB222", Name: "Dead.mkv", Status: "failed"},
	}}
	p := NewPoller(st, events.NewBus(), nil, func() OfflineClient { return fc }, 0)
	n := p.PollOnce(context.Background())
	if n != 2 {
		t.Fatalf("expected 2 updates, got %d", n)
	}
	if st.tasks[0].Status != "done" || st.tasks[1].Status != "failed" {
		t.Fatalf("unexpected task statuses: %+v", st.tasks)
	}
}

func TestNextOfflinePollDelayFourTiers(t *testing.T) {
	if got := NextOfflinePollDelay(30 * time.Second); got != 15*time.Second {
		t.Fatalf("<2m want 15s, got %v", got)
	}
	if got := NextOfflinePollDelay(5 * time.Minute); got != 60*time.Second {
		t.Fatalf("2-10m want 60s, got %v", got)
	}
	if got := NextOfflinePollDelay(30 * time.Minute); got != 180*time.Second {
		t.Fatalf("10-60m want 180s, got %v", got)
	}
	if got := NextOfflinePollDelay(2 * time.Hour); got != 300*time.Second {
		t.Fatalf(">60m want 300s, got %v", got)
	}
}

func TestPollerCallbackWorkerExitsOnCancel(t *testing.T) {
	st := &memTaskStore{}
	p := NewPoller(st, events.NewBus(), nil, func() OfflineClient { return nil }, time.Hour)
	called := make(chan struct{}, 1)
	p.SetOnTaskEvent(func(ctx context.Context, task TaskItem, status, detail string) {
		select {
		case called <- struct{}{}:
		default:
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		p.Run(ctx)
		close(done)
	}()

	p.emitTaskEvent(ctx, TaskItem{ID: 1}, "done", "")
	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for callback worker")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Poller.Run did not exit after ctx cancel")
	}
}
