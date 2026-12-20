package agent

import (
	"context"
	"testing"
	"time"
)

func TestLoopDeadline_QueueWaitDoesNotConsumeServiceBudget(t *testing.T) {
	loop := &Loop{config: LoopConfig{MaxLoopDuration: 100 * time.Millisecond}}
	ctx, dl := loop.newLoopDeadline(context.Background(), 100*time.Millisecond)

	// Simulate 90ms wall clock elapsed, of which 70ms was spent waiting in the
	// provider queue -> only 20ms of service time was consumed.
	dl.start = time.Now().Add(-90 * time.Millisecond)
	dl.queueTracker.RecordWait(70 * time.Millisecond)

	if expired, _ := dl.check(ctx); expired {
		t.Fatal("turn should not expire when queue wait accounts for most of elapsed wall clock")
	}

	// Once service time itself exceeds 100ms (180ms total - 70ms queue = 110ms), it expires.
	dl.start = time.Now().Add(-180 * time.Millisecond)
	if expired, _ := dl.check(ctx); !expired {
		t.Fatal("turn must expire once service time exceeds MaxLoopDuration")
	}
}

func TestLoopDeadline_InteractiveSoftPromptContinueExtendsDeadline(t *testing.T) {
	prompted := false
	loop := &Loop{config: LoopConfig{
		MaxLoopDuration: 100 * time.Millisecond,
		LongTurn: LongTurnPolicy{
			Interactive:          true,
			SoftDeadlineFraction: 0.7,
			SoftDeadlinePrompt: func(ctx context.Context, info SoftDeadlineInfo) SoftDeadlineDecision {
				prompted = true
				return SoftDeadlineDecision{Continue: true, Extension: 80 * time.Millisecond}
			},
		},
	}}
	ctx, dl := loop.newLoopDeadline(context.Background(), 100*time.Millisecond)
	dl.start = time.Now().Add(-80 * time.Millisecond)

	if expired, limit := dl.check(ctx); expired {
		t.Fatalf("expected continue decision to extend deadline, got expired (limit=%v)", limit)
	}
	if !prompted {
		t.Fatal("expected soft deadline prompt to fire for interactive turn")
	}
	// At 120ms elapsed it is still within 180ms extended limit.
	dl.start = time.Now().Add(-120 * time.Millisecond)
	if expired, _ := dl.check(ctx); expired {
		t.Fatal("expected turn to remain alive inside extended deadline")
	}
}

func TestLoopDeadline_InteractiveSoftPromptAbortOrTimeoutStopsTurn(t *testing.T) {
	loop := &Loop{config: LoopConfig{
		MaxLoopDuration: 100 * time.Millisecond,
		LongTurn: LongTurnPolicy{
			Interactive:          true,
			SoftDeadlineFraction: 0.7,
			SoftDeadlinePrompt: func(ctx context.Context, info SoftDeadlineInfo) SoftDeadlineDecision {
				return SoftDeadlineDecision{Continue: false}
			},
		},
	}}
	ctx, dl := loop.newLoopDeadline(context.Background(), 100*time.Millisecond)
	dl.start = time.Now().Add(-80 * time.Millisecond)

	if expired, _ := dl.check(ctx); !expired {
		t.Fatal("expected abort/timeout decision to expire turn cleanly")
	}
}

func TestLoopDeadline_NonInteractiveNeverPrompts(t *testing.T) {
	prompted := false
	loop := &Loop{config: LoopConfig{
		MaxLoopDuration: 100 * time.Millisecond,
		LongTurn: LongTurnPolicy{
			Interactive:          false,
			SoftDeadlineFraction: 0.5,
			SoftDeadlinePrompt: func(ctx context.Context, info SoftDeadlineInfo) SoftDeadlineDecision {
				prompted = true
				return SoftDeadlineDecision{Continue: true, Extension: time.Minute}
			},
		},
	}}
	ctx, dl := loop.newLoopDeadline(context.Background(), 100*time.Millisecond)
	dl.start = time.Now().Add(-80 * time.Millisecond)

	if expired, _ := dl.check(ctx); expired {
		t.Fatal("non-interactive turn should still run until hard deadline")
	}
	if prompted {
		t.Fatal("non-interactive turn must never trigger soft-deadline prompt")
	}
}
