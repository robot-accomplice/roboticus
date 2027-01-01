package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type stubSearchFilesTool struct {
	patterns []string
}

func (s *stubSearchFilesTool) Name() string          { return "search_files" }
func (s *stubSearchFilesTool) Description() string   { return "search files" }
func (s *stubSearchFilesTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (s *stubSearchFilesTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}}}`)
}
func (s *stubSearchFilesTool) Execute(_ context.Context, argsJSON string, _ *agenttools.Context) (*agenttools.Result, error) {
	var args struct {
		Pattern string `json:"pattern"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &args)
	s.patterns = append(s.patterns, args.Pattern)
	return &agenttools.Result{Output: fmt.Sprintf("No matches found for pattern %q.", args.Pattern)}, nil
}

func TestLoop_SearchRequestFourDistinctQueriesNotSuppressed(t *testing.T) {
	searchTool := &stubSearchFilesTool{}
	reg := NewToolRegistry()
	reg.Register(searchTool)

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "search_files", Arguments: `{"pattern":"TODO"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c2", Type: "function", Function: llm.ToolCallFunc{Name: "search_files", Arguments: `{"pattern":"FIXME"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c3", Type: "function", Function: llm.ToolCallFunc{Name: "search_files", Arguments: `{"pattern":"WIP"}`}}}},
			{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{ID: "c4", Type: "function", Function: llm.ToolCallFunc{Name: "search_files", Arguments: `{"pattern":"BUG"}`}}}},
			{Model: "m", Provider: "p", Content: "No leftover unfinished-work marker comments were found in the workspace."},
		},
	}

	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 2 // low threshold to prove search tasks are exempt
	rec := &recordingToolCallRecorder{}
	loop := NewLoop(cfg, LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: rec,
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-search", "agent-1", "TestBot")
	sess.AddUserMessage("Search the workspace for any leftover unfinished-work marker comments developers leave behind, and list them.")
	sess.SetTaskVerificationHints("task", "moderate", "execute_directly", nil)

	obs := &recordingObserver{}
	reply, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess)
	if err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if reply != "No leftover unfinished-work marker comments were found in the workspace." {
		t.Fatalf("unexpected reply: %q", reply)
	}
	if len(searchTool.patterns) != 4 {
		t.Fatalf("expected all 4 distinct search_files queries to run, got %d (%v)", len(searchTool.patterns), searchTool.patterns)
	}
	for _, ev := range obs.events {
		if ev.eventType == "read_only_exploration_stopped" {
			t.Fatalf("search task must not be suppressed by read-only exploration guard: %+v", ev.details)
		}
	}
}
