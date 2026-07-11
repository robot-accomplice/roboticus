package agent

import (
	"context"
	"testing"
	"time"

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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	// Stand-in operator: approve the pending request the moment the loop creates it.
	go func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if p := approvals.ListPending(); len(p) > 0 {
				_ = approvals.Approve(p[0].ID, "test-operator")
				return
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()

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
