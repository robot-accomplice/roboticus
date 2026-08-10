package agent

import (
	"context"
	"encoding/json"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

type dangerousTestTool struct{}

func (t *dangerousTestTool) Name() string               { return "drop_table" }
func (t *dangerousTestTool) Description() string        { return "dangerous test tool" }
func (t *dangerousTestTool) Risk() agenttools.RiskLevel { return agenttools.RiskDangerous }
func (t *dangerousTestTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *dangerousTestTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	return &agenttools.Result{Output: "executed", Source: "builtin"}, nil
}

// With NO policy engine wired (l.policy == nil), enforceToolPolicy must FAIL CLOSED:
// a dangerous tool is DENIED, a safe tool still proceeds. The old code returned false
// unconditionally, silently disabling the security gate for EVERY tool.
func TestEnforceToolPolicy_NilEngineFailsClosedForDangerousTool(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&dangerousTestTool{})                                                          // "drop_table", RiskDangerous
	reg.Register(&testTool{})                                                                   // "echo", RiskSafe
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Tools: reg}) // no Policy -> l.policy == nil
	session := NewSession("sess-failclosed", "agent-1", "TestBot")
	ctx := core.WithTurnID(context.Background(), "turn-failclosed")

	dangerous := llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "drop_table"}}
	if !loop.enforceToolPolicy(ctx, session, dangerous, "drop_table", "{}") {
		t.Fatal("nil policy engine must DENY a dangerous tool (fail-closed), got allowed")
	}

	safe := llm.ToolCall{ID: "c2", Type: "function", Function: llm.ToolCallFunc{Name: "echo"}}
	if loop.enforceToolPolicy(ctx, session, safe, "echo", "{}") {
		t.Fatal("nil policy engine must still allow a safe tool, got denied")
	}
}
