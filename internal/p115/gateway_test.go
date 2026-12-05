package p115

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestGatewayCooldownShedsBackground(t *testing.T) {
	gw := NewGateway(10 * time.Millisecond)
	gw.TriggerCooldown(120 * time.Millisecond)

	if err := gw.Acquire(context.Background(), P2Background); !errors.Is(err, ErrCooldownActive) {
		t.Fatalf("expected ErrCooldownActive for P2 during cooldown, got %v", err)
	}
	if gw.CooldownRemaining() <= 0 {
		t.Fatalf("expected positive cooldown remaining")
	}
}

func TestGatewayPacingAndCancellation(t *testing.T) {
	gw := NewGateway(20 * time.Millisecond)
	if err := gw.Acquire(context.Background(), P0Interactive); err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if err := gw.Acquire(ctx, P1ActiveTask); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded while pacing, got %v", err)
	}
}
