package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type stubDistinctQueryTableTool struct {
	calls int
}

func (s *stubDistinctQueryTableTool) Name() string               { return "query_table" }
func (s *stubDistinctQueryTableTool) Description() string        { return "query table" }
func (s *stubDistinctQueryTableTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (s *stubDistinctQueryTableTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"table":{"type":"string"}}}`)
}
func (s *stubDistinctQueryTableTool) Execute(_ context.Context, argsJSON string, _ *agenttools.Context) (*agenttools.Result, error) {
	s.calls++
	return &agenttools.Result{Output: fmt.Sprintf(`[{"call":%d,"args":%q}]`, s.calls, argsJSON)}, nil
}

func TestLoop_FirstCallToHydratedToolIsNotSuppressedByReadOnlyStreak(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&readOnlySearchTool{})
	reg.Register(&agenttools.RequestToolsTool{})
	qt := &stubDistinctQueryTableTool{}
	reg.Register(qt)

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			recallCall("o1", `{"query":"orientation 1"}`),
			recallCall("o2", `{"query":"orientation 2"}`),
			recallCall("o3", `{"query":"orientation 3"}`),
			recallCall("o4", `{"query":"orientation 4"}`),
			recallCall("o5", `{"query":"orientation 5"}`),
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "h1", Type: "function", Function: llm.ToolCallFunc{Name: "request_tools", Arguments: `{"names":["query_table"]}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "q1", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"sessions"}`}}}},
			{Model: "m", Provider: "p", Content: "Queried sessions successfully."},
		},
	}

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 4
	loop := NewLoop(cfg, LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-hydrated-first", "agent-1", "TestBot")
	sess.AddUserMessage("Create a report by querying the sessions database.")
	sess.SetTaskVerificationHints("task", "complex", "execute_directly", nil)
	sess.SetSelectedToolDefs([]llm.ToolDef{
		reg.DefFor("recall_memory"),
		reg.DefFor("request_tools"),
	})

	// Run with MaxReadOnlyExploration=4: first 4 orientation calls run, 5th is stopped once
	// or if we test 4 orientation calls + request_tools + query_table, query_table MUST run.
	// Adjust mock to 4 orientation calls + request_tools + query_table so streak == 4 (at threshold).
	mock.responses = []*llm.Response{
		recallCall("o1", `{"query":"orientation 1"}`),
		recallCall("o2", `{"query":"orientation 2"}`),
		recallCall("o3", `{"query":"orientation 3"}`),
		recallCall("o4", `{"query":"orientation 4"}`),
		{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "h1", Type: "function", Function: llm.ToolCallFunc{Name: "request_tools", Arguments: `{"names":["query_table"]}`}}}},
		{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "q1", Type: "function", Function: llm.ToolCallFunc{Name: "query_table", Arguments: `{"table":"sessions"}`}}}},
		{Model: "m", Provider: "p", Content: "Queried sessions successfully."},
	}

	if _, err := loop.Run(context.Background(), sess); err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if qt.calls != 1 {
		t.Fatalf("expected hydrated query_table to run its first call, got calls=%d", qt.calls)
	}
}

func TestLoop_TenDistinctQueryTableCallsInARowStillStops(t *testing.T) {
	reg := NewToolRegistry()
	qt := &stubDistinctQueryTableTool{}
	reg.Register(qt)

	var responses []*llm.Response
	for i := 0; i < 10; i++ {
		responses = append(responses, &llm.Response{
			Model: "m", Provider: "p",
			ToolCalls: []llm.ToolCall{{
				ID:       fmt.Sprintf("q%d", i),
				Type:     "function",
				Function: llm.ToolCallFunc{Name: "query_table", Arguments: fmt.Sprintf(`{"table":"t_%d"}`, i)},
			}},
		})
	}
	responses = append(responses, &llm.Response{Model: "m", Provider: "p", Content: "Done."})

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 4
	loop := NewLoop(cfg, LoopDeps{
		LLM:      &requestCapturingCompleter{responses: responses},
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-10-qt", "agent-1", "TestBot")
	sess.AddUserMessage("Create a summary file from the database.")
	sess.SetTaskVerificationHints("task", "complex", "execute_directly", nil)

	obs := &recordingObserver{}
	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess); err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if qt.calls > 4 {
		t.Fatalf("negative control failed: expected loop to stop at MaxReadOnlyExploration=4, ran %d calls", qt.calls)
	}
}
