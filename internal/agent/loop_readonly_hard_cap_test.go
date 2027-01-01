package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type stubVaryingGlobTool struct {
	calls      int
	sameOutput bool
}

func (s *stubVaryingGlobTool) Name() string               { return "glob_files" }
func (s *stubVaryingGlobTool) Description() string        { return "glob files" }
func (s *stubVaryingGlobTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (s *stubVaryingGlobTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}}}`)
}
func (s *stubVaryingGlobTool) Execute(_ context.Context, argsJSON string, _ *agenttools.Context) (*agenttools.Result, error) {
	s.calls++
	if s.sameOutput {
		return &agenttools.Result{Output: "no files matched"}, nil
	}
	return &agenttools.Result{Output: fmt.Sprintf("match-%d: %s", s.calls, argsJSON)}, nil
}

func TestLoop_InspectionTurnStopsAtHardLimitEvenWithNewArguments(t *testing.T) {
	glob := &stubVaryingGlobTool{sameOutput: true}
	reg := NewToolRegistry()
	reg.Register(glob)

	var responses []*llm.Response
	for i := 0; i < 30; i++ {
		responses = append(responses, &llm.Response{
			Model: "m", Provider: "p",
			ToolCalls: []llm.ToolCall{{
				ID:       fmt.Sprintf("g%d", i),
				Type:     "function",
				Function: llm.ToolCallFunc{Name: "glob_files", Arguments: fmt.Sprintf(`{"pattern":"**/config_%d*"}`, i)},
			}},
		})
	}
	responses = append(responses, &llm.Response{Model: "m", Provider: "p", Content: "No config file found."})

	cfg := DefaultLoopConfig() // MaxReadOnlyExploration=4, hardLimit=12, unchangedReadOnlyHardLimit=4
	loop := NewLoop(cfg, LoopDeps{
		LLM:      &requestCapturingCompleter{responses: responses},
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-insp-hardcap", "agent-1", "TestBot")
	sess.AddUserMessage("Find the configuration file and summarize the model settings.")
	sess.SetTaskVerificationHints("task", "moderate", "execute_directly", nil)
	sess.SetTurnEnvelopePolicy("standard", "focused_inspection", "inspection")

	obs := &recordingObserver{}
	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess); err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if glob.calls >= 12 {
		t.Fatalf("expected inspection turn with identical-hash glob results to stop well before 12 calls, ran %d", glob.calls)
	}
	sawStop := false
	sawExemption := false
	for _, ev := range obs.events {
		if ev.eventType == "read_only_exploration_stopped" {
			sawStop = true
		}
		if ev.eventType == "tool_call_finished" {
			if ex, _ := ev.details["streak_guard_exemption"].(string); ex == "exempt:focused_inspection" {
				sawExemption = true
			}
		}
	}
	if !sawStop {
		t.Fatal("expected read_only_exploration_stopped event")
	}
	if !sawExemption {
		t.Fatal("expected streak_guard_exemption=exempt:focused_inspection on tool_call_finished")
	}
}

func TestLoop_InspectionTurnEightDistinctNewResultsNotStoppedBelowHardLimit(t *testing.T) {
	glob := &stubVaryingGlobTool{sameOutput: false}
	reg := NewToolRegistry()
	reg.Register(glob)

	var responses []*llm.Response
	for i := 0; i < 8; i++ {
		responses = append(responses, &llm.Response{
			Model: "m", Provider: "p",
			ToolCalls: []llm.ToolCall{{
				ID:       fmt.Sprintf("s%d", i),
				Type:     "function",
				Function: llm.ToolCallFunc{Name: "glob_files", Arguments: fmt.Sprintf(`{"pattern":"pkg_%d/*.go"}`, i)},
			}},
		})
	}
	responses = append(responses, &llm.Response{Model: "m", Provider: "p", Content: "Found all 8 packages."})

	cfg := DefaultLoopConfig() // hardLimit = 12
	loop := NewLoop(cfg, LoopDeps{
		LLM:      &requestCapturingCompleter{responses: responses},
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-insp-8-distinct", "agent-1", "TestBot")
	sess.AddUserMessage("Search the workspace and inspect all packages.")
	sess.SetTaskVerificationHints("task", "moderate", "execute_directly", nil)
	sess.SetTurnEnvelopePolicy("standard", "focused_inspection", "inspection")

	obs := &recordingObserver{}
	reply, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess)
	if err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if reply != "Found all 8 packages." {
		t.Fatalf("reply = %q, want Found all 8 packages.", reply)
	}
	if glob.calls != 8 {
		t.Fatalf("expected all 8 distinct search calls to run below hard limit 12, got %d", glob.calls)
	}
}
