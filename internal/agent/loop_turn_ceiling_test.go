package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/session"
)

type captureInformer struct{ messages []string }

func (c *captureInformer) Inform(_ context.Context, message string) {
	c.messages = append(c.messages, message)
}

func ceilingLoop(t *testing.T, maxTurns, maxContinuations int, approvals *policy.ApprovalManager, informer UserInformer) *Loop {
	t.Helper()
	cfg := DefaultLoopConfig()
	cfg.MaxTurns = maxTurns
	cfg.MaxTurnContinuations = maxContinuations
	return NewLoop(cfg, LoopDeps{DraftJudge: answersEverything(), Approvals: approvals, Informer: informer})
}

func enabledApprovals() *policy.ApprovalManager {
	return policy.NewApprovalManager(policy.ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
}

// Below the ceiling nothing is asked and nothing is spent: the ask must be triggered by
// exhaustion, not by proximity to it.
func TestTurnCeiling_UnderCeilingDoesNotAsk(t *testing.T) {
	inf := &captureInformer{}
	l := ceilingLoop(t, 10, 0, enabledApprovals(), inf)
	if l.turnCeilingReached(context.Background(), &session.Session{ID: "s"}, 10, 10, "think") {
		t.Error("turn 10 of 10 must not stop the run")
	}
	if len(inf.messages) != 0 {
		t.Errorf("no ask below the ceiling, got %v", inf.messages)
	}
}

// An UNATTENDED run (no informer: API session, cron, benchmark) must enforce the ceiling
// IMMEDIATELY. Opening an approval nobody can see would block the run until the approval timeout
// for no possible benefit.
func TestTurnCeiling_UnattendedRunEnforcesImmediately(t *testing.T) {
	l := ceilingLoop(t, 3, 0, enabledApprovals(), nil)
	if !l.turnCeilingReached(context.Background(), &session.Session{ID: "s"}, 4, 3, "think") {
		t.Error("an unattended run must stop at the ceiling rather than wait on an ask")
	}
}

// With approvals disabled there is no decision mechanism at all, so the ceiling stands.
func TestTurnCeiling_ApprovalsDisabledEnforces(t *testing.T) {
	inf := &captureInformer{}
	l := ceilingLoop(t, 3, 0, policy.NewApprovalManager(policy.ApprovalsConfig{Enabled: false}), inf)
	if !l.turnCeilingReached(context.Background(), &session.Session{ID: "s"}, 4, 3, "think") {
		t.Error("with approvals disabled the ceiling must be enforced")
	}
	if len(inf.messages) != 0 {
		t.Errorf("must not ask when no decision can be made, got %v", inf.messages)
	}
}

// The whole point: an approved continuation lets the run CONTINUE, and the extra turns are real
// (the ceiling actually moves), not just a logged intention.
func TestTurnCeiling_ApprovedContinuationExtendsTheBudget(t *testing.T) {
	approvals := enabledApprovals()
	inf := &captureInformer{}
	l := ceilingLoop(t, 5, 0, approvals, inf)
	sess := &session.Session{ID: "s"}

	go approveWhenPending(approvals, "")

	if l.turnCeilingReached(context.Background(), sess, 6, 5, "think") {
		t.Fatal("an approved continuation must let the run continue")
	}
	l.mu.Lock()
	granted, newMax := l.grantedTurns, l.effectiveMaxTurnsLocked()
	l.mu.Unlock()
	if granted != 5 {
		t.Errorf("one allotment is the configured ceiling (5), got %d", granted)
	}
	if newMax != 10 {
		t.Errorf("effective ceiling must move to 10, got %d", newMax)
	}
	if len(inf.messages) != 1 || !strings.Contains(inf.messages[0], "more turns") {
		t.Errorf("the user must be told the run is blocked on their answer, got %v", inf.messages)
	}
}

// The operator's budget is finite: once spent, the ceiling is enforced without asking again.
// Otherwise an approve-loop could run forever.
func TestTurnCeiling_ContinuationBudgetIsBounded(t *testing.T) {
	approvals := enabledApprovals()
	inf := &captureInformer{}
	l := ceilingLoop(t, 5, 1, approvals, inf) // exactly one continuation allowed
	sess := &session.Session{ID: "s"}

	go approveWhenPending(approvals, "")
	if l.turnCeilingReached(context.Background(), sess, 6, 5, "think") {
		t.Fatal("the first continuation must be granted")
	}
	asksAfterFirst := len(inf.messages)

	if !l.turnCeilingReached(context.Background(), sess, 11, 10, "think") {
		t.Error("with the continuation budget spent the ceiling must be enforced")
	}
	if len(inf.messages) != asksAfterFirst {
		t.Errorf("must not ask again once the budget is spent, got %v", inf.messages)
	}
}

// 0 means auto, so the operator gets core.DefaultMaxTurnContinuations extensions rather than none.
// Reading 0 literally would silently disable continuations for every default install.
func TestTurnCeiling_ZeroContinuationsMeansAuto(t *testing.T) {
	l := ceilingLoop(t, 7, 0, enabledApprovals(), &captureInformer{})
	allotment, granted, remaining := l.continuationBudget()
	if allotment != 7 {
		t.Errorf("one allotment is the configured ceiling, got %d", allotment)
	}
	if granted != 0 {
		t.Errorf("nothing granted yet, got %d", granted)
	}
	if remaining != core.DefaultMaxTurnContinuations {
		t.Errorf("0 must resolve to auto (%d), got %d", core.DefaultMaxTurnContinuations, remaining)
	}
}

// approveWhenPending approves the first pending continuation request it sees.
func approveWhenPending(m *policy.ApprovalManager, _ string) {
	for {
		for _, req := range m.ListPending() {
			if req.ToolName == core.TurnContinuationApprovalTool {
				_ = m.Approve(req.ID, "test-operator")
				return
			}
		}
	}
}
