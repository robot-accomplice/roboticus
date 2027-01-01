package agent

import (
	"context"
	"testing"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pathargs"
	"roboticus/internal/testutil"
)

// TestEnforceToolPolicy_WritesTheDenialToTheAuditTrail pins that a denied tool call leaves a
// record in policy_decisions.
//
// The defect this encodes: policy_decisions had a schema, a repository with its own passing unit
// tests, an HTTP audit route, a retention policy classified as "authority/policy decision
// records; accountability trail", and hygiene age rules -- and NO production writer anywhere.
// PolicyRepository.RecordDecision had zero callers. So every one of those surfaces served an
// empty table: the audit route answered "no policy decisions" for a system that had been denying
// tool calls the whole time.
//
// That is worse than having no trail at all. An absent trail is obviously absent; an empty one
// reads as positive evidence that nothing was ever denied. The repository's own tests could not
// catch it, because they call the writer directly -- exactly the gap between "the unit works" and
// "the unit is wired" that only a test at the enforcement point closes.
func TestEnforceToolPolicy_WritesTheDenialToTheAuditTrail(t *testing.T) {
	store := testutil.TempStore(t)
	reg := NewToolRegistry()
	reg.Register(&dangerousTestTool{})
	// No policy engine: the fail-closed branch denies the dangerous tool, which is a denial
	// decided by the framework and therefore just as accountable as an engine rule's.
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Tools: reg, Store: store})
	session := NewSession("sess-audit", "agent-1", "TestBot")
	ctx := core.WithTurnID(context.Background(), "turn-audit")

	call := llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "drop_table"}}
	if !loop.enforceToolPolicy(ctx, session, call, "drop_table", "{}") {
		t.Fatal("a dangerous tool with no policy engine must be denied; the test has no denial to audit")
	}

	decisions, err := db.NewPolicyRepository(store).ListByTurn(ctx, "turn-audit")
	if err != nil {
		t.Fatalf("read policy decisions: %v", err)
	}
	if len(decisions) != 1 {
		t.Fatalf("policy_decisions holds %d rows for the turn, want 1: the denial was enforced and "+
			"returned to the model but left no accountability record", len(decisions))
	}
	d := decisions[0]
	if d.Decision != "deny" {
		t.Errorf("Decision = %q, want deny", d.Decision)
	}
	if d.ToolName != "drop_table" {
		t.Errorf("ToolName = %q, want drop_table", d.ToolName)
	}
	if d.Reason == "" {
		t.Error("Reason is empty: a trail that records THAT something was denied but not WHY " +
			"cannot answer the question an audit is opened to answer")
	}
}

// An ALLOWED call must not be recorded. The trail exists to preserve refusals; recording every
// permitted call would bury them in a firehose, and the tool_calls ledger already records what ran.
func TestEnforceToolPolicy_DoesNotAuditAnAllowedCall(t *testing.T) {
	store := testutil.TempStore(t)
	reg := NewToolRegistry()
	reg.Register(&testTool{}) // "echo", RiskSafe
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Tools: reg, Store: store})
	session := NewSession("sess-audit-allow", "agent-1", "TestBot")
	ctx := core.WithTurnID(context.Background(), "turn-audit-allow")

	call := llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "echo"}}
	if loop.enforceToolPolicy(ctx, session, call, "echo", "{}") {
		t.Fatal("a safe tool must be allowed")
	}
	decisions, err := db.NewPolicyRepository(store).ListByTurn(ctx, "turn-audit-allow")
	if err != nil {
		t.Fatalf("read policy decisions: %v", err)
	}
	if len(decisions) != 0 {
		t.Errorf("an allowed call wrote %d audit rows; the trail is for refusals", len(decisions))
	}
}

// KOP-203: a path_protection denial must leave a policy_decisions row through EVERY destination
// alias. Before the fix, a sink call with no destination was allowed, so the trail showed nothing.
// This runs through enforceToolPolicy, the enforcement point, because a rule-level test cannot
// prove the row is written.
func TestEnforceToolPolicy_WriteSinkAliasDenialIsAudited(t *testing.T) {
	store := testutil.TempStore(t)
	reg := NewToolRegistry()
	reg.Register(&agenttools.WriteFileTool{})
	reg.Register(&agenttools.EditFileTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Tools: reg, Store: store, Policy: policy.NewEngine(policy.DefaultConfig())})
	session := NewSession("sess-audit-alias", "agent-1", "TestBot")
	session.Authority = core.AuthorityOperator

	cases := map[string]string{"missing destination": `{"content":"x"}`}
	for _, alias := range pathargs.FileAliases {
		cases[alias] = `{"` + alias + `":".env","content":"x","old_text":"a","new_text":"b"}`
	}
	for _, toolName := range []string{"write_file", "edit_file"} {
		for name, args := range cases {
			t.Run(toolName+"/"+name, func(t *testing.T) {
				turnID := "turn-" + toolName + "-" + name
				ctx := core.WithTurnID(context.Background(), turnID)
				call := llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: toolName, Arguments: args}}
				if !loop.enforceToolPolicy(ctx, session, call, toolName, args) {
					t.Fatalf("%s %s was not denied", toolName, args)
				}
				decisions, err := db.NewPolicyRepository(store).ListByTurn(ctx, turnID)
				if err != nil {
					t.Fatalf("read policy decisions: %v", err)
				}
				if len(decisions) != 1 || decisions[0].RuleName != "path_protection" || decisions[0].Decision != "deny" {
					t.Fatalf("policy_decisions = %+v, want one path_protection deny row", decisions)
				}
			})
		}
	}
}
