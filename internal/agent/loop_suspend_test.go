package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/llm"
)

// TestLoop_AsyncApproval_SuspendThenResumeExecutesOnce is the yield-resume correctness core.
// A gated tool call in async approval mode must:
//  1. SUSPEND the turn (Run returns ErrTurnSuspended) and NOT run the tool before approval,
//     while opening a pending approval and retaining the call on the session for resume;
//  2. after the operator approves, RESUME on re-run and execute the call EXACTLY ONCE;
//  3. be idempotent — a further re-run must not re-execute the already-resolved call.
//
// This encodes the double-execution hazard the design vote converged on: an approved gated
// action (which may be side-effecting) must fire once and only once across suspend/resume.
func TestLoop_AsyncApproval_SuspendThenResumeExecutesOnce(t *testing.T) {
	gatedTool := &namedTestTool{name: "browser_click", output: "clicked"}
	reg := NewToolRegistry()
	reg.Register(gatedTool)

	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		Async:      true,
		GatedTools: []string{"browser_click"},
	})

	toolCall := llm.ToolCall{
		ID:       "call-1",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"url":"#go"}`},
	}

	session := NewSession("sess-async", "agent-1", "TestBot")
	session.AddUserMessage("click the button")

	newLoop := func(resp *llm.Response) *Loop {
		return NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
			LLM:       &mockCompleter{responses: []*llm.Response{resp}},
			Tools:     reg,
			Approvals: approvals,
			Context:   NewContextBuilder(DefaultContextConfig()),
		})
	}

	// --- Run 1: the model emits the gated call -> the turn SUSPENDS. ---
	loop1 := newLoop(&llm.Response{Content: "acting", ToolCalls: []llm.ToolCall{toolCall}})
	if _, err := loop1.Run(context.Background(), session); !errors.Is(err, ErrTurnSuspended) {
		t.Fatalf("run1: expected ErrTurnSuspended, got %v", err)
	}
	if gatedTool.calls != 0 {
		t.Fatalf("run1: gated tool must NOT run before approval; ran %d times", gatedTool.calls)
	}
	if loop1.State() != StateSuspended {
		t.Errorf("run1: expected StateSuspended, got %v", loop1.State())
	}
	if loop1.suspended == nil {
		t.Fatal("run1: expected loop.suspended to be set")
	}
	approvalID := loop1.suspended.approvalID
	if got := approvals.Status(approvalID); got != policy.ApprovalPending {
		t.Fatalf("run1: expected pending approval %q, got %q", approvalID, got)
	}
	if len(session.PendingToolCalls()) != 1 {
		t.Fatalf("run1: expected the call retained for resume, got %d pending", len(session.PendingToolCalls()))
	}

	// --- Operator approves. ---
	if err := approvals.Approve(approvalID, "operator"); err != nil {
		t.Fatalf("approve: %v", err)
	}

	// --- Run 2 (resume): re-run the same session -> execute the approved call, then finish. ---
	loop2 := newLoop(&llm.Response{Content: "done"})
	if _, err := loop2.Run(context.Background(), session); err != nil {
		t.Fatalf("run2: unexpected error: %v", err)
	}
	if gatedTool.calls != 1 {
		t.Fatalf("run2: approved call must run exactly once on resume; ran %d times", gatedTool.calls)
	}
	if loop2.State() != StateDone {
		t.Errorf("run2: expected StateDone, got %v", loop2.State())
	}

	// --- Run 3 (idempotency): the call is resolved -> must NOT re-execute. ---
	loop3 := newLoop(&llm.Response{Content: "nothing to do"})
	if _, err := loop3.Run(context.Background(), session); err != nil {
		t.Fatalf("run3: unexpected error: %v", err)
	}
	if gatedTool.calls != 1 {
		t.Fatalf("run3 (idempotency): approved call re-executed; calls=%d want 1", gatedTool.calls)
	}
}

// The async DENIAL path, which had no coverage of its own (KOP-105 (#339)). The synchronous gate and the
// yield-resume gate are two separate implementations of the same rule, in two functions, each with
// its own denial branch -- exactly the shape where a fix lands on one and misses the other. The
// synchronous denial is pinned in loop_approval_gate_test.go; this pins the async one.
//
// A suspended turn that the operator DENIES must resume, not execute, and tell the model why.
func TestLoop_AsyncApproval_DeniedResumeNeverExecutes(t *testing.T) {
	gatedTool := &namedTestTool{name: "browser_click", output: "clicked"}
	reg := NewToolRegistry()
	reg.Register(gatedTool)

	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		Async:      true,
		GatedTools: []string{"browser_click"},
	})

	toolCall := llm.ToolCall{
		ID:       "call-1",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"url":"#go"}`},
	}
	session := NewSession("sess-async-deny", "agent-1", "TestBot")
	session.AddUserMessage("click the button")

	newLoop := func(resp *llm.Response) *Loop {
		return NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
			LLM:       &mockCompleter{responses: []*llm.Response{resp}},
			Tools:     reg,
			Approvals: approvals,
			Context:   NewContextBuilder(DefaultContextConfig()),
		})
	}

	loop1 := newLoop(&llm.Response{Content: "acting", ToolCalls: []llm.ToolCall{toolCall}})
	if _, err := loop1.Run(context.Background(), session); !errors.Is(err, ErrTurnSuspended) {
		t.Fatalf("run1: expected ErrTurnSuspended, got %v", err)
	}
	if loop1.suspended == nil {
		t.Fatal("run1: expected loop.suspended to be set")
	}
	approvalID := loop1.suspended.approvalID

	if err := approvals.Deny(approvalID, "operator", "not authorized for this run"); err != nil {
		t.Fatalf("deny: %v", err)
	}

	// Resume: the decision is DENIED, so the call must be skipped and the turn must finish.
	loop2 := newLoop(&llm.Response{Content: "understood, I did not click"})
	if _, err := loop2.Run(context.Background(), session); err != nil {
		t.Fatalf("run2: a denial is a normal outcome, not an error: %v", err)
	}
	if gatedTool.calls != 0 {
		t.Fatalf("run2: a DENIED gated tool executed %d time(s) on resume: the operator said no and the framework ran it anyway", gatedTool.calls)
	}

	var sawRefusal bool
	for _, m := range session.Messages() {
		if m.Role == "tool" && strings.Contains(m.Content, "not approved by the operator") {
			sawRefusal = true
		}
	}
	if !sawRefusal {
		t.Error("the denial was not surfaced to the model as a tool result; it will re-issue the same call and suspend again")
	}
}
