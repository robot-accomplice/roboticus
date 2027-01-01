package agent

import (
	"context"
	"encoding/json"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type stubWriteFileTool struct {
	calls int
}

func (s *stubWriteFileTool) Name() string               { return "write_file" }
func (s *stubWriteFileTool) Description() string        { return "write file" }
func (s *stubWriteFileTool) Risk() agenttools.RiskLevel { return agenttools.RiskCaution }
func (s *stubWriteFileTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}}}`)
}
func (s *stubWriteFileTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	s.calls++
	return &agenttools.Result{Output: "wrote file"}, nil
}

func TestLoop_EchoBetweenReadOnlyCallsDoesNotResetStreak(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&readOnlySearchTool{})
	reg.Register(&agenttools.EchoTool{})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			recallCall("r1", `{"query":"q1"}`),
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "e1", Type: "function", Function: llm.ToolCallFunc{Name: "echo", Arguments: `{"message":"probe1"}`}}}},
			recallCall("r2", `{"query":"q2"}`),
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "e2", Type: "function", Function: llm.ToolCallFunc{Name: "echo", Arguments: `{"message":"probe2"}`}}}},
			recallCall("r3", `{"query":"q3"}`), // must be stopped because streak is 2 (not reset by echo)
			{Model: "m", Provider: "p", Content: "Done."},
		},
	}

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 2
	loop := NewLoop(cfg, LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := churnSession()
	obs := &recordingObserver{}
	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess); err != nil {
		t.Fatalf("loop.Run: %v", err)
	}

	stopped := false
	sawStreakField := false
	for _, ev := range obs.events {
		if ev.eventType == "read_only_exploration_stopped" {
			stopped = true
		}
		if ev.eventType == "tool_call_finished" {
			if _, ok := ev.details["exploration_streak"]; ok {
				sawStreakField = true
			}
		}
	}
	if !stopped {
		t.Fatal("expected read_only_exploration_stopped when echo interleaved between recall_memory calls")
	}
	if !sawStreakField {
		t.Fatal("expected exploration_streak field on tool_call_finished events")
	}
}

func TestLoop_WriteFileBetweenReadOnlyCallsResetsStreak(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&readOnlySearchTool{})
	wf := &stubWriteFileTool{}
	reg.Register(wf)

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			recallCall("r1", `{"query":"q1"}`),
			recallCall("r2", `{"query":"q2"}`),
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "w1", Type: "function", Function: llm.ToolCallFunc{Name: "write_file", Arguments: `{"path":"a.txt","content":"hello"}`}}}},
			recallCall("r3", `{"query":"q3"}`),
			{Model: "m", Provider: "p", Content: "Done."},
		},
	}

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 2
	loop := NewLoop(cfg, LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := churnSession()
	obs := &recordingObserver{}
	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess); err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if wf.calls != 1 {
		t.Fatalf("write_file calls = %d, want 1", wf.calls)
	}
	for _, ev := range obs.events {
		if ev.eventType == "read_only_exploration_stopped" {
			t.Fatalf("negative control failed: write_file must reset read-only streak: %+v", ev.details)
		}
	}
}
