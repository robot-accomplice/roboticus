package agent

import (
	"context"
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// TestLoop_PolicyDenialRunsBeforeTheApprovalGate pins the dispatch order (KOP-425): the policy
// engine decides first, and only a call the policy permits can reach the approval gate.
//
// WHY THE ORDER MATTERS. The approval gate asks a person to approve a call. If the gate runs
// first, a call that policy will refuse anyway still (1) opens an approval request, (2) suspends
// the turn, and (3) asks the operator a question whose "yes" cannot take effect, because the
// resumed call is then denied by policy. That spends the operator's attention on a dead question
// and teaches them that approving does nothing. Worse, the approval record reads as "operator
// approved drop_table" for a call that never could run.
//
// The tool here is dangerous and there is no policy engine, so policy fails closed and denies it.
// It is also gated with approvals enabled, so a gate that ran first would suspend the turn.
func TestLoop_PolicyDenialRunsBeforeTheApprovalGate(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model: "m", Provider: "p",
				ToolCalls: []llm.ToolCall{{
					ID: "call-denied", Type: "function",
					Function: llm.ToolCallFunc{Name: "drop_table", Arguments: `{}`},
				}},
			},
			{Model: "m", Provider: "p", Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&dangerousTestTool{})
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"drop_table"},
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-order", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "drop_table"}}})
	sess.AddUserMessage("drop the table")
	ctx := core.WithTurnID(context.Background(), "turn-order")

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("Run: %v (a policy-denied call must not suspend the turn for approval)", err)
	}
	if n := len(approvals.ListAll()); n != 0 {
		t.Fatalf("approval requests = %d, want 0: the gate asked the operator about a call policy denies", n)
	}
}
