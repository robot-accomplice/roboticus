package agent

import (
	"context"
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/llm"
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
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

	disabled := NewLoop(DefaultLoopConfig(), LoopDeps{Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled: false, GatedTools: []string{camera},
	})})
	if disabled.consentConfirmedForCall(camera, `{}`) {
		t.Error("approvals disabled: no human confirmed the call, so consent must NOT be reported confirmed")
	}

	enabled := NewLoop(DefaultLoopConfig(), LoopDeps{Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled: true, GatedTools: []string{camera},
	})})
	if !enabled.consentConfirmedForCall(camera, `{}`) {
		t.Error("approvals enabled + gated: reaching execution means the operator approved this call, so consent is confirmed")
	}

	none := NewLoop(DefaultLoopConfig(), LoopDeps{})
	if none.consentConfirmedForCall(camera, `{}`) {
		t.Error("no approvals engine: nothing confirmed the call")
	}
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

	lifted := NewLoop(DefaultLoopConfig(), LoopDeps{Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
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

	gatedByRule := NewLoop(DefaultLoopConfig(), LoopDeps{Approvals: policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled: true,
		Rules: []policy.ApprovalRule{{
			Name: "any capture", Tool: camera, Field: "purpose", Pattern: `.`, Action: policy.ApprovalActionAsk,
		}},
	})})
	if !gatedByRule.consentConfirmedForCall(camera, `{"purpose":"desk check"}`) {
		t.Error("an ask rule gated the call, so an operator approved it and consent is confirmed")
	}
}

// KOP-416: the requester recorded with an approval carries the conversation the turn came from, so
// the notice can go back to that conversation and not to the sender's user id.
func TestApprovalRequester_CarriesTheTurnsConversation(t *testing.T) {
	sess := &Session{
		SecurityClaim:  &core.SecurityClaim{SenderID: "U0BCXTE17F1", Channel: "slack"},
		ReplyRecipient: "C0AQ7M2PL4N",
	}
	got := approvalRequester(sess)
	want := policy.Requester{SenderID: "U0BCXTE17F1", Platform: "slack", ChatID: "C0AQ7M2PL4N"}
	if got != want {
		t.Fatalf("approvalRequester = %+v, want %+v", got, want)
	}
}
