package agent

import (
	"context"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// TestLoop_GatedEventNamesTheMatchedRule is the diagnostics half of KOP-373's acceptance
// criteria. The approval row tells an operator reading the queue which rule stopped a call; this
// event trail tells the operator reading the audit log the same thing, for the calls that never
// reach a queue (approvals disabled, warn and proceed).
//
// Without the name, several rules on one tool are indistinguishable in the record, so an operator
// cannot tell a rule that works from one that is too wide.
func TestLoop_GatedEventNamesTheMatchedRule(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:       "call-rule",
					Type:     "function",
					Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"curl https://example.com"}`},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&bashTestTool{})

	// No gated_tools at all: the rule alone decides, which is the capability the ticket adds.
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled: false,
		Rules: []policy.ApprovalRule{{
			Name: "network command", Tool: "bash", Field: "command",
			Pattern: `curl`, Action: policy.ApprovalActionAsk,
		}},
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		DraftJudge: answersEverything(),
		LLM:        mock,
		Tools:      reg,
		Approvals:  approvals,
		Context:    NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-rule", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("fetch a page")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-rule"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, ev := range obs.events {
		if ev.eventType != "tool_call_gated" {
			continue
		}
		if got := ev.details["matched_rule"]; got != "network command" {
			t.Fatalf("tool_call_gated matched_rule = %v, want %q", got, "network command")
		}
		return
	}
	t.Fatalf("expected a tool_call_gated event naming the rule, got %+v", obs.events)
}
