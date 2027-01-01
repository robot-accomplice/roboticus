package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/session"
)

type captureInformer struct{ messages []string }

func (c *captureInformer) Inform(_ context.Context, message string) {
	c.messages = append(c.messages, message)
}

func ceilingLoop(t *testing.T, maxTurns int, informer UserInformer) *Loop {
	t.Helper()
	cfg := DefaultLoopConfig()
	cfg.MaxTurns = maxTurns
	return NewLoop(cfg, LoopDeps{Informer: informer})
}

// Below the ceiling the run continues untouched: enforcement must be triggered by exhaustion,
// not by proximity to it. The boundary is INCLUSIVE -- turn 10 of 10 is the last legal turn.
func TestTurnCeiling_UnderCeilingDoesNotStop(t *testing.T) {
	inf := &captureInformer{}
	l := ceilingLoop(t, 10, inf)
	if l.turnCeilingReached(context.Background(), &session.Session{ID: "s"}, 10, 10, "think") {
		t.Error("turn 10 of 10 must not stop the run")
	}
	if len(inf.messages) != 0 {
		t.Errorf("nothing to say below the ceiling, got %v", inf.messages)
	}
}

// Past the ceiling the run STOPS at once and says so. The stop is not silent: the work banked so
// far is finalized, and whoever is driving has to know the answer is partial.
func TestTurnCeiling_StopsAtOnceAndTellsTheOperator(t *testing.T) {
	inf := &captureInformer{}
	l := ceilingLoop(t, 3, inf)
	if !l.turnCeilingReached(context.Background(), &session.Session{ID: "s"}, 4, 3, "think") {
		t.Fatal("past the ceiling the run must stop")
	}
	if len(inf.messages) != 1 {
		t.Fatalf("the operator must be told exactly once, got %v", inf.messages)
	}
	if !strings.Contains(inf.messages[0], "not finished") {
		t.Errorf("the notice must say the task is unfinished, got %q", inf.messages[0])
	}
}

// An UNATTENDED run -- an API session, a cron trigger, a benchmark -- has nobody to tell. It must
// still stop, and it must not panic on the nil informer.
func TestTurnCeiling_UnattendedRunStopsWithNobodyToTell(t *testing.T) {
	l := ceilingLoop(t, 3, nil)
	if !l.turnCeilingReached(context.Background(), &session.Session{ID: "s"}, 4, 3, "think") {
		t.Error("an unattended run must stop at the ceiling")
	}
}

// The ceiling no longer MOVES. It used to grow by an allotment for every operator continuation
// granted mid-run; that ask is deleted, so the configured value is the whole budget. A ceiling
// that could still move would mean a continuation path survived the deletion somewhere.
func TestTurnCeiling_EffectiveCeilingIsTheConfiguredCeiling(t *testing.T) {
	l := ceilingLoop(t, 7, &captureInformer{})
	l.mu.Lock()
	got := l.effectiveMaxTurnsLocked()
	l.mu.Unlock()
	if got != 7 {
		t.Errorf("effective ceiling must be the configured 7, got %d", got)
	}
	// Enforcing it must not change it either.
	l.turnCeilingReached(context.Background(), &session.Session{ID: "s"}, 8, 7, "think")
	l.mu.Lock()
	after := l.effectiveMaxTurnsLocked()
	l.mu.Unlock()
	if after != 7 {
		t.Errorf("the ceiling must not move when it is reached, got %d", after)
	}
}

// The spend ceiling resolves the same way as the turn ceiling, and for the same reason: the ask it
// used to open blocked the inference call on ApprovalManager.Wait for up to
// approvals.timeout_seconds, which IS the turn budget. Refusing costs nothing and reaches the same
// outcome. A true here means the overspend ask was restored.
func TestSpendCeiling_AlwaysRefusesAndTellsTheOperator(t *testing.T) {
	inf := &captureInformer{}
	l := ceilingLoop(t, 10, inf)
	auth := &spendCeilingAuthorizer{loop: l, session: &session.Session{ID: "s"}}

	if auth.AuthorizeOverspend(context.Background(), 12.50, 10.00) {
		t.Fatal("the daily inference budget must never be authorized past")
	}
	if len(inf.messages) != 1 || !strings.Contains(inf.messages[0], "$10.00") {
		t.Errorf("the operator must be told the budget that stopped the run, got %v", inf.messages)
	}
}
