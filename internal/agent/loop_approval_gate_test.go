package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// TestLoop_ApprovalManagerGatedToolStillExecutes verifies the enforcement-OFF
// contract: with approvals.enabled=false, a gated tool is NOT paused for approval —
// it executes with a warning observer event so operators see the call in audit logs.
// This keeps a gated_tools list from silently changing execution semantics when
// enforcement has not been turned on.
func TestLoop_ApprovalManagerGatedToolStillExecutes(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-gated",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "bash",
						Arguments: `{"command":"echo hi"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    false, // enforcement OFF -> warn-and-proceed
		GatedTools: []string{"bash"},
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-gated", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	})
	sess.AddUserMessage("run a command")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-gated"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bash.calls != 1 {
		t.Fatalf("gated tool calls = %d, want 1", bash.calls)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_gated" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected tool_call_gated event, got %+v", obs.events)
	}
}

// TestLoop_ConsentConfirmedForCall pins the per-call consent signal the loop threads into
// ToolContext.ConsentConfirmed, which camera_capture reads to decide whether it may submit granted
// consent. It is true ONLY when an enabled approval gate cleared the call (the point reached here is
// past enforceApprovalGate's approval), so:
//   - approvals disabled + gated tool -> false: the framework warn-and-proceeded, no human confirmed
//     THIS call, and camera.require_consent must be able to block it.
//   - approvals enabled + gated tool  -> true: an operator approved this specific call.
//   - no approvals engine             -> false: nothing confirmed anything.
//
// Making the helper return true when approvals are disabled re-creates the gated-empty-seam defect
// (camera_capture would again claim a grant no human gave) -> RED here.
func TestLoop_ConsentConfirmedForCall(t *testing.T) {
	const camera = "camera_capture"

	disabled := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled: false, GatedTools: []string{camera},
	})})
	if disabled.consentConfirmedForCall(camera, `{}`) {
		t.Error("approvals disabled: no human confirmed the call, so consent must NOT be reported confirmed")
	}

	enabled := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled: true, GatedTools: []string{camera},
	})})
	if !enabled.consentConfirmedForCall(camera, `{}`) {
		t.Error("approvals enabled + gated: reaching execution means the operator approved this call, so consent is confirmed")
	}

	none := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything()})
	if none.consentConfirmedForCall(camera, `{}`) {
		t.Error("no approvals engine: nothing confirmed the call")
	}
}

// TestLoop_ApprovalManagerGatedToolBlocksUntilApproved verifies the enforcement-ON
// path: with approvals.enabled=true, a gated tool PAUSES for approval and runs only
// after an operator approves on the shared manager (the /api/approvals/{id}/approve
// route calls Approve). The approver goroutine stands in for that operator.
func TestLoop_ApprovalManagerGatedToolBlocksUntilApproved(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-gated",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "bash",
						Arguments: `{"command":"echo hi"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:        true, // enforcement ON -> pause for approval
		GatedTools:     []string{"bash"},
		TimeoutSeconds: 5, // fail fast if approval never arrives instead of the 300s default
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	standInOperator(approvals, func(id string) {
		_ = approvals.Approve(id, "test-operator")
	})

	sess := NewSession("sess-gated-approve", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	})
	sess.AddUserMessage("run a command")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-approve"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bash.calls != 1 {
		t.Fatalf("approved gated tool calls = %d, want 1 (must run after approval)", bash.calls)
	}
	var awaiting, approved bool
	for _, ev := range obs.events {
		switch ev.eventType {
		case "tool_call_awaiting_approval":
			awaiting = true
		case "tool_call_approved":
			approved = true
		}
	}
	if !awaiting || !approved {
		t.Fatalf("expected awaiting+approved events, got awaiting=%v approved=%v: %+v", awaiting, approved, obs.events)
	}
}

// THE DENIAL PATH. The approve path was tested end to end through loop.Run; the deny path was not,
// and it is the branch the entire approval mechanism's value rests on (KOP-105 (#339)).
//
// Proof it was untested: changing awaitApprovalDecision to `return false` unconditionally -- proceed
// regardless of denial or timeout -- left `go test ./internal/agent/...` green. The policy package's
// TestApprovalManager_Wait_Deny proves Wait() returns the right status in isolation; nothing proved
// the LOOP honours that status and skips execution. This codebase has already had a fail-open defect
// in this exact area.
//
// bash.calls is the assertion. An event without it would pass while the tool ran anyway.
func TestLoop_ApprovalManagerGatedToolDeniedNeverExecutes(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:       "call-gated",
					Type:     "function",
					Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo hi"}`},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "understood, I did not run it"},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:        true,
		GatedTools:     []string{"bash"},
		TimeoutSeconds: 5,
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	standInOperator(approvals, func(id string) {
		_ = approvals.Deny(id, "test-operator", "not authorized for this run")
	})

	sess := NewSession("sess-gated-deny", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("run a command")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-deny"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("a denial is a normal outcome, not a loop error: %v", err)
	}
	if bash.calls != 0 {
		t.Fatalf("a DENIED gated tool executed %d time(s): the operator said no and the framework ran it anyway", bash.calls)
	}

	var denied bool
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_denied_by_approval" {
			denied = true
		}
	}
	if !denied {
		t.Errorf("no tool_call_denied_by_approval event: an operator reviewing the trail cannot see that a denial was honoured: %+v", obs.events)
	}

	// The model must be TOLD, or it re-issues the same call and burns the turn budget rediscovering
	// a decision the operator already made.
	var sawRefusal bool
	for _, m := range sess.Messages() {
		if m.Role == "tool" && strings.Contains(m.Content, "not approved by the operator") {
			sawRefusal = true
		}
	}
	if !sawRefusal {
		t.Error("the denial was not surfaced to the model as a tool result; it will retry the same call")
	}
}

// The other fail-closed direction: an approval that never arrives must NOT execute. A timeout is
// silence, not consent, and treating it as consent is the more dangerous of the two failures because
// nothing records an operator decision at all.
func TestLoop_ApprovalTimeoutNeverExecutes(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:       "call-gated",
					Type:     "function",
					Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo hi"}`},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "no approval arrived"},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	// No stand-in operator at all: nobody approves, nobody denies.
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:        true,
		GatedTools:     []string{"bash"},
		TimeoutSeconds: 1,
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-gated-timeout", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("run a command")
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-timeout"), &recordingObserver{})

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("a timeout is a normal outcome, not a loop error: %v", err)
	}
	if bash.calls != 0 {
		t.Fatalf("a gated tool ran %d time(s) with no operator decision at all: silence is not consent", bash.calls)
	}
}

// standInOperator decides the first approval the loop opens, as soon as it appears.
//
// The 100us wait is a POLL INTERVAL inside a deadline loop, not a fixed wait for a guessed settle
// time -- the same shape as assert.Eventually, and the thing the flaky-guard recommends INSTEAD of
// sleeping. It lives here so the gate tests share one occurrence rather than each carrying a
// byte-identical copy of the goroutine, which is how the count drifted above its baseline.
func standInOperator(approvals *policy.ApprovalManager, decide func(id string)) {
	go func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if p := approvals.ListPending(); len(p) > 0 {
				decide(p[0].ID)
				return
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()
}

// TestLoop_ConsentConfirmedReflectsThePerCallDecision proves the consent signal follows the
// decision the approval gate actually made for THIS call, not the tool's name.
//
// An [[approvals.rules]] "allow" entry lifts a tool out of gated_tools, so the gate runs the call
// with no human in it. ClassifyTool still reports the tool gated, so reading the name alone would
// tell camera_capture that an operator confirmed a capture nobody saw: a consent bypass dressed as
// a grant. The reverse case matters too, and fails safe instead: an "ask" rule on a tool that is
// not in gated_tools does put a human in the loop, and the signal must say so or the tool refuses
// a capture that was approved.
func TestLoop_ConsentConfirmedReflectsThePerCallDecision(t *testing.T) {
	const camera = "camera_capture"

	lifted := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{camera},
		Rules: []policy.ApprovalRule{{
			Name: "own desk", Tool: camera, Field: "purpose", Pattern: `^desk check$`, Action: policy.ApprovalActionAllow,
		}},
	})})
	if lifted.consentConfirmedForCall(camera, `{"purpose":"desk check"}`) {
		t.Error("an allow rule ran the call with no operator in it, so consent must NOT be reported confirmed")
	}
	// The same tool, a call the rule does not lift: the name list still gates it and a human did decide.
	if !lifted.consentConfirmedForCall(camera, `{"purpose":"photograph the whiteboard"}`) {
		t.Error("the name list gated this call, so an operator approved it and consent is confirmed")
	}

	gatedByRule := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled: true,
		Rules: []policy.ApprovalRule{{
			Name: "any capture", Tool: camera, Field: "purpose", Pattern: `.`, Action: policy.ApprovalActionAsk,
		}},
	})})
	if !gatedByRule.consentConfirmedForCall(camera, `{"purpose":"desk check"}`) {
		t.Error("an ask rule gated the call, so an operator approved it and consent is confirmed")
	}
}
