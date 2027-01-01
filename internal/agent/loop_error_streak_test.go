package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type stubQueryTableTool struct {
	calls int
	okOn  map[string]bool
}

func (s *stubQueryTableTool) Name() string               { return "query_table" }
func (s *stubQueryTableTool) Description() string        { return "query table" }
func (s *stubQueryTableTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (s *stubQueryTableTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"table":{"type":"string"}}}`)
}
func (s *stubQueryTableTool) Execute(_ context.Context, argsJSON string, _ *agenttools.Context) (*agenttools.Result, error) {
	s.calls++
	var args struct {
		Table string `json:"table"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &args)
	if s.okOn[args.Table] {
		return &agenttools.Result{Output: `[{"id":1}]`}, nil
	}
	return nil, errors.New("table " + args.Table + " not found in hippocampus registry")
}

func TestLoop_ConsecutiveToolErrorsWithDifferentArgsStopsAtLimit(t *testing.T) {
	qt := &stubQueryTableTool{}
	reg := NewToolRegistry()
	reg.Register(qt)

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"t1"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c2", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"t2"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c3", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"t3"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c4", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"t4"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c5", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"t5"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c6", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"t6"}`}}}},
			{Model: "m", Provider: "p", Content: "No matching tables are registered in the hippocampus registry."},
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-err-streak", "agent-1", "TestBot")
	sess.AddUserMessage("Look up how many sessions were created today by querying the database.")

	obs := &recordingObserver{}
	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess); err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if qt.calls != maxConsecutiveToolErrors {
		t.Fatalf("query_table ran %d times, want %d (must stop at error streak limit)", qt.calls, maxConsecutiveToolErrors)
	}
	foundStop := false
	maxSeenStreak := 0
	for _, ev := range obs.events {
		if ev.eventType == "tool_error_streak_stopped" {
			foundStop = true
		}
		if ev.eventType == "tool_call_finished" {
			if s, ok := ev.details["tool_error_streak"].(int); ok && s > maxSeenStreak {
				maxSeenStreak = s
			}
		}
	}
	if !foundStop {
		t.Fatal("expected tool_error_streak_stopped diagnostic event")
	}
	if maxSeenStreak != maxConsecutiveToolErrors {
		t.Fatalf("max recorded tool_error_streak = %d, want %d", maxSeenStreak, maxConsecutiveToolErrors)
	}
}

func TestLoop_AlternatingToolErrorsAndSuccessesDoNotStop(t *testing.T) {
	qt := &stubQueryTableTool{okOn: map[string]bool{"good": true}}
	reg := NewToolRegistry()
	reg.Register(qt)

	var responses []*llm.Response
	for i := 0; i < 6; i++ {
		responses = append(responses,
			&llm.Response{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: fmt.Sprintf("e%d", i), Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: fmt.Sprintf(`{"table":"bad_%d"}`, i)}}}},
			&llm.Response{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: fmt.Sprintf("s%d", i), Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"good"}`}}}},
		)
	}
	responses = append(responses, &llm.Response{Model: "m", Provider: "p", Content: "Done."})

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      &requestCapturingCompleter{responses: responses},
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-alt-err", "agent-1", "TestBot")
	sess.AddUserMessage("Check the tables.")
	obs := &recordingObserver{}

	reply, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess)
	if err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if reply != "Done." {
		t.Fatalf("reply = %q, want Done.", reply)
	}
	for _, ev := range obs.events {
		if ev.eventType == "tool_error_streak_stopped" {
			t.Fatalf("alternating errors and successes must not trigger tool_error_streak_stopped: %+v", ev.details)
		}
	}
}
