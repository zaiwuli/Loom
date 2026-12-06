package p115

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Priority defines scheduling tiers for 115 API requests.
type Priority int

const (
	// P0Interactive is reserved for Web UI interactions (folder picker, user clicks).
	P0Interactive Priority = iota
	// P1ActiveTask is used by active offline polling, extraction, and archive execution.
	P1ActiveTask
	// P2Background is used by low-priority periodic scans and metadata backfill.
	P2Background
)

var ErrCooldownActive = errors.New("p115 gateway in risk-control cooldown")

// Gateway throttles 115 API requests with priority pacing and WAF cooldown backoff.
type Gateway struct {
	minInterval time.Duration

	mu          sync.Mutex
	nextSlot    time.Time
	cooldownEnd time.Time
	p0Waiting   int
}

func NewGateway(minInterval time.Duration) *Gateway {
	if minInterval <= 0 {
		minInterval = 350 * time.Millisecond
	}
	return &Gateway{minInterval: minInterval}
}

// Acquire blocks until the caller's priority tier is allowed to issue a 115 request.
func (g *Gateway) Acquire(ctx context.Context, prio Priority) error {
	if prio == P0Interactive {
		g.mu.Lock()
		g.p0Waiting++
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			g.p0Waiting--
			g.mu.Unlock()
		}()
	}

	for {
		g.mu.Lock()
		now := time.Now()

		// During WAF/rate-limit cooldown, shed background scans and fail fast if cooldown is long.
		if now.Before(g.cooldownEnd) {
			wait := time.Until(g.cooldownEnd)
			g.mu.Unlock()
			if prio == P2Background || wait > 10*time.Second {
				return ErrCooldownActive
			}
			if err := sleepCtx(ctx, wait); err != nil {
				return err
			}
			continue
		}

		// Yield to pending P0 interactive requests so background jobs never starve the UI.
		if prio > P0Interactive && g.p0Waiting > 0 {
			g.mu.Unlock()
			if err := sleepCtx(ctx, 50*time.Millisecond); err != nil {
				return err
			}
			continue
		}

		// Reserve the next pacing slot.
		interval := g.minInterval
		if prio == P2Background {
			interval = g.minInterval * 2
		}
		if now.Before(g.nextSlot) {
			wait := time.Until(g.nextSlot)
			g.mu.Unlock()
			if err := sleepCtx(ctx, wait); err != nil {
				return err
			}
			continue
		}

		g.nextSlot = now.Add(interval)
		g.mu.Unlock()
		return nil
	}
}

// TriggerCooldown pauses requests after detecting a 115 WAF/405/rate-limit response.
func (g *Gateway) TriggerCooldown(d time.Duration) {
	if d <= 0 {
		return
	}
	g.mu.Lock()
	until := time.Now().Add(d)
	if until.After(g.cooldownEnd) {
		g.cooldownEnd = until
	}
	g.mu.Unlock()
}

// ResetCooldown clears any active risk-control cooldown (e.g. after updating 115 Cookie).
func (g *Gateway) ResetCooldown() {
	g.mu.Lock()
	g.cooldownEnd = time.Time{}
	g.mu.Unlock()
}

// CooldownRemaining reports remaining risk-control cooldown duration.
func (g *Gateway) CooldownRemaining() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().Before(g.cooldownEnd) {
		return time.Until(g.cooldownEnd)
	}
	return 0
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
