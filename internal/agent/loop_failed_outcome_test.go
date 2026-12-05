package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// failingFetchTool returns no Go error but reports its own failure, as ghola does for a non-zero exit.
type failingFetchTool struct{}

func (failingFetchTool) Name() string                     { return "ghola" }
func (failingFetchTool) Description() string              { return "fake ghola" }
func (failingFetchTool) Risk() agenttools.RiskLevel       { return agenttools.RiskSafe }
func (failingFetchTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (failingFetchTool) Execute(context.Context, string, *agenttools.Context) (*agenttools.Result, error) {
	return &agenttools.Result{Output: "exit status 2\nghola 1.0.0\nUsage: ghola [options] URL...",
		Source: "builtin", Outcome: agenttools.OutcomeFailed}, nil
}

// On 2026-12-05 (turn 58dbe809) ghola failed with exit 2, and the deadline fallback joined its usage
// text three times into the reply. A tool that reports OutcomeFailed must reach the session as a
// failed call: the fallback, the elision note and the denial summary all read ToolFailed.
func TestLoop_ReportedFailureIsAFailedCall(t *testing.T) {
	call := &llm.Response{ToolCalls: []llm.ToolCall{{ID: "g1", Type: "function",
		Function: llm.ToolCallFunc{Name: "ghola", Arguments: `{"url":"https://example.com/"}`}}}}
	mock := &mockCompleter{responses: []*llm.Response{call, {Content: ""}}}
	reg := NewToolRegistry()
	reg.Register(failingFetchTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{LLM: mock, Tools: reg, Context: NewContextBuilder(DefaultContextConfig())})
	session := NewSession("sess-fail", "agent-1", "TestBot")
	session.AddUserMessage("find bars near the hotel")

	reply, err := loop.Run(core.WithTurnID(context.Background(), "turn-fail"), session)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, m := range session.Messages() {
		if m.Role == "tool" && m.ToolCallID == "g1" && !m.ToolFailed {
			t.Errorf("the failed ghola call reached the session with ToolFailed=false")
		}
	}
	if strings.Contains(reply, "Usage: ghola") {
		t.Errorf("the reply carries ghola's usage text: %q", reply)
	}
}
