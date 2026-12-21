package worker

import (
	"context"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/p115"
)

const cloudExtractPollTimeout = 4 * time.Hour

type pollerCallbackJob struct {
	ctx    context.Context
	task   TaskItem
	status string
	detail string
}

type TaskItem struct {
	ID        int64
	Kind      string
	Title     string
	Status    string
	Stage     string
	Identity  string
	SourceURI string
	TargetCID string
}

type TaskStore interface {
	ListActiveOfflineTasks(ctx context.Context) ([]TaskItem, error)
	TransitionTaskStatus(ctx context.Context, id int64, allowedFrom []string, status, stage, detail string) (bool, error)
	AppendLog(ctx context.Context, topic, level, msg string)
}

type OfflineClient interface {
	OfflineSnapshot(ctx context.Context) ([]p115.OfflineTask, error)
	ExtractStatus(ctx context.Context, remoteID string) (string, error)
}

type Poller struct {
	store       TaskStore
	bus         *events.Bus
	gateway     *p115.Gateway
	getClient   func() OfflineClient
	interval    time.Duration
	onTaskEvent func(ctx context.Context, t TaskItem, status, detail string)

	mu                sync.Mutex
	lastWarnAt        time.Time
	firstSeen         map[int64]time.Time
	nextPollAt        map[int64]time.Time
	extractFirstSeen  map[int64]time.Time
	extractNextPollAt map[int64]time.Time
	cbCh              chan pollerCallbackJob
	cbOnce            sync.Once
	cbWG              sync.WaitGroup
}

// NextOfflinePollDelay implements Ark's 4-tier stepped backoff for long-running/stalled offline tasks:
// <2m: 15s | 2m-10m: 60s | 10m-60m: 180s | >60m: 300s.
func NextOfflinePollDelay(age time.Duration) time.Duration {
	switch {
	case age < 2*time.Minute:
		return 15 * time.Second
	case age < 10*time.Minute:
		return 60 * time.Second
	case age < 60*time.Minute:
		return 180 * time.Second
	default:
		return 300 * time.Second
	}
}

func NewPoller(store TaskStore, bus *events.Bus, gateway *p115.Gateway, getClient func() OfflineClient, interval time.Duration) *Poller {
	if interval <= 0 {
		interval = 20 * time.Second
	}
	return &Poller{
		store:             store,
		bus:               bus,
		gateway:           gateway,
		getClient:         getClient,
		interval:          interval,
		firstSeen:         make(map[int64]time.Time),
		nextPollAt:        make(map[int64]time.Time),
		extractFirstSeen:  make(map[int64]time.Time),
		extractNextPollAt: make(map[int64]time.Time),
		cbCh:              make(chan pollerCallbackJob, 64),
	}
}

func (p *Poller) SetOnTaskEvent(fn func(ctx context.Context, t TaskItem, status, detail string)) {
	p.onTaskEvent = fn
}

func (p *Poller) warnThrottled(ctx context.Context, msg string) {
	p.mu.Lock()
	shouldLog := time.Since(p.lastWarnAt) > 5*time.Minute
	if shouldLog {
		p.lastWarnAt = time.Now()
	}
	p.mu.Unlock()
	if shouldLog {
		p.store.AppendLog(ctx, "tasks", "warn", msg)
	}
}

func (p *Poller) ensureCallbackWorker(ctx context.Context) {
	p.cbOnce.Do(func() {
		p.cbWG.Add(1)
		go func() {
			defer p.cbWG.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-p.cbCh:
					func() {
						defer func() {
							if rec := recover(); rec != nil {
								log.Printf("loom poller task callback panic (task #%d): %v\n%s", job.task.ID, rec, string(debug.Stack()))
								p.store.AppendLog(context.Background(), "tasks", "error", fmt.Sprintf("任务 #%d 完成回调异常：%v", job.task.ID, rec))
							}
						}()
						if p.onTaskEvent != nil {
							p.onTaskEvent(job.ctx, job.task, job.status, job.detail)
						}
					}()
				}
			}
		}()
	})
}

func (p *Poller) emitTaskEvent(ctx context.Context, t TaskItem, status, detail string) {
	if p.onTaskEvent == nil || ctx.Err() != nil {
		return
	}
	p.ensureCallbackWorker(ctx)
	select {
	case p.cbCh <- pollerCallbackJob{ctx: ctx, task: t, status: status, detail: detail}:
	case <-ctx.Done():
	default:
		log.Printf("loom poller callback queue full, running inline for task #%d", t.ID)
		p.onTaskEvent(ctx, t, status, detail)
	}
}

// Run executes the polling loop until ctx is canceled and waits for the callback worker.
// The first pass runs immediately so startup does not wait a full interval
// before in-flight tasks are checked.
func (p *Poller) Run(ctx context.Context) {
	defer p.cbWG.Wait()
	p.runTick(ctx)
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.runTick(ctx)
		}
	}
}

func (p *Poller) runTick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("loom poller tick recovered from panic: %v", r)
		}
	}()
	p.PollOnce(ctx)
}

// Start runs the background polling loop until ctx is canceled, recovering per-tick panics.
func (p *Poller) Start(ctx context.Context) {
	go p.Run(ctx)
}

// PollOnce checks all active offline_poll and extract_poll tasks against 115.
func (p *Poller) PollOnce(ctx context.Context) int {
	client := p.getClient()
	if client == nil {
		return 0
	}
	active, err := p.store.ListActiveOfflineTasks(ctx)
	if err != nil || len(active) == 0 {
		return 0
	}

	var offlineTasks []TaskItem
	var extractTasks []TaskItem
	for _, t := range active {
		switch t.Stage {
		case "extract_poll":
			extractTasks = append(extractTasks, t)
		default:
			offlineTasks = append(offlineTasks, t)
		}
	}

	updated := 0

	now := time.Now()
	activeOfflineIDs := make(map[int64]bool, len(offlineTasks))
	dueOffline := make([]TaskItem, 0, len(offlineTasks))
	p.mu.Lock()
	if p.firstSeen == nil {
		p.firstSeen = make(map[int64]time.Time)
	}
	if p.nextPollAt == nil {
		p.nextPollAt = make(map[int64]time.Time)
	}
	for _, t := range offlineTasks {
		activeOfflineIDs[t.ID] = true
		if _, ok := p.firstSeen[t.ID]; !ok {
			p.firstSeen[t.ID] = now
			dueOffline = append(dueOffline, t)
			continue
		}
		nextAt, hasNext := p.nextPollAt[t.ID]
		if !hasNext || !now.Before(nextAt) {
			dueOffline = append(dueOffline, t)
		}
	}
	for id := range p.firstSeen {
		if !activeOfflineIDs[id] {
			delete(p.firstSeen, id)
			delete(p.nextPollAt, id)
		}
	}
	p.mu.Unlock()

	if len(dueOffline) > 0 {
		if p.gateway == nil || p.gateway.Acquire(ctx, p115.P1ActiveTask) == nil {
			snap, err := client.OfflineSnapshot(ctx)
			p.mu.Lock()
			for _, t := range dueOffline {
				age := now.Sub(p.firstSeen[t.ID])
				p.nextPollAt[t.ID] = now.Add(NextOfflinePollDelay(age))
			}
			p.mu.Unlock()
			if err != nil {
				p.warnThrottled(ctx, "拉取 115 离线进度失败（请检查 Cookie 或网络）："+p115.HumanizeError(err))
				if p115.IsFatalRiskError(err) {
					return updated
				}
			} else {
				byHash := make(map[string]p115.OfflineTask, len(snap))
				byURL := make(map[string]p115.OfflineTask, len(snap))
				for _, item := range snap {
					if h := strings.ToLower(strings.TrimSpace(item.InfoHash)); h != "" {
						byHash[h] = item
					}
					if u := strings.ToLower(strings.TrimSpace(item.URL)); u != "" {
						byURL[u] = item
					}
				}
				for _, t := range offlineTasks {
					key := strings.ToLower(strings.TrimSpace(t.Identity))
					remote, ok := byHash[key]
					if !ok && strings.TrimSpace(t.SourceURI) != "" {
						remote, ok = byURL[strings.ToLower(strings.TrimSpace(t.SourceURI))]
					}
					if !ok {
						remote, ok = byURL[key]
					}
					if !ok {
						continue
					}
					switch remote.Status {
					case "success":
						detail := fmt.Sprintf("115 云端离线已完成（%s），可在解压中心扫描或等待自动接力解压", remote.Name)
						if remote.Name == "" {
							detail = "115 云端离线已完成，可在解压中心扫描或等待自动接力解压"
						}
						if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "done", "done", detail); ok {
							updated++
							p.store.AppendLog(ctx, "tasks", "info", fmt.Sprintf("任务 #%d 离线完成：%s", t.ID, t.Title))
							p.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 离线完成", t.ID)})
							p.emitTaskEvent(ctx, t, "done", detail)
						}
					case "failed":
						detail := "115 云端离线失败（死链或资源失效），可点击续跑重试"
						if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "failed", "offline_poll", detail); ok {
							updated++
							p.store.AppendLog(ctx, "tasks", "warn", fmt.Sprintf("任务 #%d 离线失败：%s", t.ID, t.Title))
							p.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 离线失败", t.ID)})
							p.emitTaskEvent(ctx, t, "failed", detail)
						}
					}
				}
			}
		}
	}

	activeExtractIDs := make(map[int64]bool, len(extractTasks))
	p.mu.Lock()
	if p.extractFirstSeen == nil {
		p.extractFirstSeen = make(map[int64]time.Time)
	}
	if p.extractNextPollAt == nil {
		p.extractNextPollAt = make(map[int64]time.Time)
	}
	for _, t := range extractTasks {
		activeExtractIDs[t.ID] = true
		if _, ok := p.extractFirstSeen[t.ID]; !ok {
			p.extractFirstSeen[t.ID] = now
		}
	}
	for id := range p.extractFirstSeen {
		if !activeExtractIDs[id] {
			delete(p.extractFirstSeen, id)
			delete(p.extractNextPollAt, id)
		}
	}
	p.mu.Unlock()

	for _, t := range extractTasks {
		p.mu.Lock()
		firstAt := p.extractFirstSeen[t.ID]
		nextAt, hasNext := p.extractNextPollAt[t.ID]
		p.mu.Unlock()

		age := now.Sub(firstAt)
		if age > cloudExtractPollTimeout {
			detail := "115 云端解压轮询超时（超过 4 小时未结束），已标记失败并释放队列"
			if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "failed", "extract_poll", detail); ok {
				updated++
				p.store.AppendLog(ctx, "extract", "error", fmt.Sprintf("云端解压超时：%s", t.Title))
				p.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压超时：%s", t.Title)})
				p.emitTaskEvent(ctx, t, "failed", detail)
			}
			continue
		}
		if hasNext && now.Before(nextAt) {
			continue
		}

		if p.gateway != nil {
			if err := p.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				break
			}
		}
		st, err := client.ExtractStatus(ctx, t.Identity)
		p.mu.Lock()
		p.extractNextPollAt[t.ID] = now.Add(NextOfflinePollDelay(age))
		p.mu.Unlock()
		if err != nil {
			p.warnThrottled(ctx, "查询 115 云端解压进度失败："+p115.HumanizeError(err))
			if p115.IsFatalRiskError(err) {
				break
			}
			continue
		}
		switch st {
		case "success":
			detail := "115 云端解压已完成，产出已就绪并生成交接清单"
			if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "done", "done", detail); ok {
				updated++
				p.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("云端解压完成：%s", t.Title))
				p.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压完成：%s", t.Title)})
				p.emitTaskEvent(ctx, t, "done", detail)
			}
		case "failed":
			detail := "115 云端解压失败，请检查密码或改用本地解压"
			if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "failed", "extract_poll", detail); ok {
				updated++
				p.store.AppendLog(ctx, "extract", "error", fmt.Sprintf("云端解压失败：%s", t.Title))
				p.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压失败：%s", t.Title)})
				p.emitTaskEvent(ctx, t, "failed", detail)
			}
		}
	}

	return updated
}
