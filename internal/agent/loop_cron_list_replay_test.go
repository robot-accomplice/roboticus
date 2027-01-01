package agent

import (
	"context"
	"encoding/json"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type stubCronListTool struct {
	listCalls int
}

func (s *stubCronListTool) Name() string               { return "cron" }
func (s *stubCronListTool) Description() string        { return "cron stub" }
func (s *stubCronListTool) Risk() agenttools.RiskLevel { return agenttools.RiskCaution }
func (s *stubCronListTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"}}}`)
}
func (s *stubCronListTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	s.listCalls++
	return &agenttools.Result{Output: "No cron jobs found."}, nil
}

func TestLoop_TwoCronListCallsInOneTurnBothRun(t *testing.T) {
	cronStub := &stubCronListTool{}
	reg := NewToolRegistry()
	reg.Register(cronStub)

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "cron", Arguments: `{"action":"list"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c2", Type: "function", Function: llm.ToolCallFunc{Name: "cron", Arguments: `{"action":"list"}`}}}},
			{Model: "m", Provider: "p", Content: "There are no scheduled cron jobs."},
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-cron-list", "agent-1", "TestBot")
	sess.AddUserMessage("Check scheduled tasks.")

	obs := &recordingObserver{}
	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess); err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if cronStub.listCalls != 2 {
		t.Fatalf("cron list ran %d times, want 2 (must not be suppressed as side-effecting replay)", cronStub.listCalls)
	}
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_replay_suppressed" {
			t.Fatalf("cron list was suppressed as side-effecting replay: %+v", ev.details)
		}
	}
}
