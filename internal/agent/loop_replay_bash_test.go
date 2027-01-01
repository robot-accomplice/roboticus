package agent

import (
	"context"
	"encoding/json"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// fakeBashTool stands in for the bash tool by name: replay protection is chosen by tool name.
type fakeBashTool struct{ commands []string }

func (t *fakeBashTool) Name() string                     { return "bash" }
func (t *fakeBashTool) Description() string              { return "fake bash" }
func (t *fakeBashTool) Risk() agenttools.RiskLevel       { return agenttools.RiskSafe }
func (t *fakeBashTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t *fakeBashTool) Execute(_ context.Context, params string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.commands = append(t.commands, params)
	return &agenttools.Result{Output: "ok", Source: "builtin"}, nil
}

func bashCall(id, command string) *llm.Response {
	args, _ := json.Marshal(map[string]string{"command": command})
	return &llm.Response{ToolCalls: []llm.ToolCall{{ID: id, Type: "function",
		Function: llm.ToolCallFunc{Name: "bash", Arguments: string(args)}}}}
}

// A bash command reads the state that other commands leave behind. On 2026-12-05 (turn 5eb5278d)
// the model ran `cat funchal.json`, rewrote funchal.json with a second command, then ran the same
// `cat` again to read the new file. The replay guard blocked it twice as a "duplicate replay of a
// successful side-effecting call", and the model got no data. A repeat is a replay only while no
// other bash command has run since; an immediate repeat is still blocked.
func TestLoop_BashRepeatAfterAnotherCommandIsNotAReplay(t *testing.T) {
	mock := &mockCompleter{responses: []*llm.Response{
		bashCall("c1", "cat funchal.json"),
		bashCall("c2", "rustormy -o json > funchal.json"),
		bashCall("c3", "cat funchal.json"),
		bashCall("c4", "cat funchal.json"),
		{Content: "Done."},
	}}
	reg := NewToolRegistry()
	bash := &fakeBashTool{}
	reg.Register(bash)
	recorder := &recordingToolCallRecorder{}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{LLM: mock, Tools: reg, Recorder: recorder, Context: NewContextBuilder(DefaultContextConfig())})
	session := NewSession("sess-bash", "agent-1", "TestBot")
	session.AddUserMessage("get the forecast")

	if _, err := loop.Run(core.WithTurnID(context.Background(), "turn-bash"), session); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(bash.commands) != 3 {
		t.Fatalf("bash ran %d commands, want 3 (the re-read after the rewrite runs; the immediate repeat does not): %v", len(bash.commands), bash.commands)
	}
	if got := recorder.records[3].Status; got != "suppressed_replay" {
		t.Fatalf("the immediate repeat was recorded %q, want suppressed_replay", got)
	}
}
