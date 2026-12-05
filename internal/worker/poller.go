package worker

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/p115"
)

type TaskItem struct {
	ID       int64
	Title    string
	Status   string
	Stage    string
	Identity string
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
	store     TaskStore
	bus       *events.Bus
	gateway   *p115.Gateway
	getClient func() OfflineClient
	interval  time.Duration

	mu          sync.Mutex
	lastWarnAt  time.Time
}

func NewPoller(store TaskStore, bus *events.Bus, gateway *p115.Gateway, getClient func() OfflineClient, interval time.Duration) *Poller {
	if interval <= 0 {
		interval = 20 * time.Second
	}
	return &Poller{
		store:     store,
		bus:       bus,
		gateway:   gateway,
		getClient: getClient,
		interval:  interval,
	}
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

// Start runs the background polling loop until ctx is canceled, recovering per-tick panics.
func (p *Poller) Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(p.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				func() {
					defer func() {
						if r := recover(); r != nil {
							log.Printf("loom poller tick recovered from panic: %v", r)
						}
					}()
					p.PollOnce(ctx)
				}()
			}
		}
	}()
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

	if len(offlineTasks) > 0 {
		if p.gateway == nil || p.gateway.Acquire(ctx, p115.P1ActiveTask) == nil {
			snap, err := client.OfflineSnapshot(ctx)
			if err != nil {
				p.warnThrottled(ctx, "拉取 115 离线进度失败（请检查 Cookie 或网络）："+err.Error())
			} else {
				byHash := make(map[string]p115.OfflineTask, len(snap))
				for _, item := range snap {
					if h := strings.ToLower(strings.TrimSpace(item.InfoHash)); h != "" {
						byHash[h] = item
					}
				}
				for _, t := range offlineTasks {
					key := strings.ToLower(strings.TrimSpace(t.Identity))
					remote, ok := byHash[key]
					if !ok {
						continue
					}
					switch remote.Status {
					case "success":
						detail := fmt.Sprintf("115 云端离线已完成（%s），可点击右侧「去整理」归档", remote.Name)
						if remote.Name == "" {
							detail = "115 云端离线已完成，可点击右侧「去整理」归档"
						}
						if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "done", "done", detail); ok {
							updated++
							p.store.AppendLog(ctx, "tasks", "info", fmt.Sprintf("任务 #%d 离线完成：%s", t.ID, t.Title))
							p.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 离线完成", t.ID)})
						}
					case "failed":
						if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "failed", "offline_poll", "115 云端离线失败（死链或资源失效），可点击续跑重试"); ok {
							updated++
							p.store.AppendLog(ctx, "tasks", "warn", fmt.Sprintf("任务 #%d 离线失败：%s", t.ID, t.Title))
							p.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 离线失败", t.ID)})
						}
					}
				}
			}
		}
	}

	for _, t := range extractTasks {
		if p.gateway != nil {
			if err := p.gateway.Acquire(ctx, p115.P1ActiveTask); err != nil {
				break
			}
		}
		st, err := client.ExtractStatus(ctx, t.Identity)
		if err != nil {
			continue
		}
		switch st {
		case "success":
			if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "done", "done", "115 云端解压已完成，可点击「去整理」扫描归档"); ok {
				updated++
				p.store.AppendLog(ctx, "extract", "info", fmt.Sprintf("云端解压完成：%s", t.Title))
				p.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压完成：%s", t.Title)})
			}
		case "failed":
			if ok, _ := p.store.TransitionTaskStatus(ctx, t.ID, []string{"running"}, "failed", "extract_poll", "115 云端解压失败，建议改用本地 7zzs 解压"); ok {
				updated++
				p.store.AppendLog(ctx, "extract", "error", fmt.Sprintf("云端解压失败：%s", t.Title))
				p.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: fmt.Sprintf("云端解压失败：%s", t.Title)})
			}
		}
	}

	return updated
}
