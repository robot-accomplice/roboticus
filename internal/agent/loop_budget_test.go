// Code organization: test file split by responsibility (~500-line cap). Progress-recovery
// and generation-budget (finish_reason=length) loop behavior, split from loop_churn_test.go.
package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// The Rule-14 counterpart to termination: when a same-route no-progress streak was
// building (turn 1 = placeholder, streak=1) but the next same-route sample changes shape
// (turn 2 = a real answer), the streak RESETS instead of terminating. That escape must be
// recorded (same_route_streak_recovered, prior_streak=1) so a soak can measure the
// recovery rate that decides whether MaxSameRouteNoProgress should drop to 1 on a slow
// local route — the decision cannot be made blind (Duncan: recorded state can't attribute
// it, so instrument first).
func TestLoop_RecordsSameRouteStreakRecovery(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: ""},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Here is the real answer."},
		},
	}
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 2
	loop := NewLoop(cfg, LoopDeps{
		// The churning route produces an empty response (no progress); the recovery turn produces one
		// that is. Scripted in that order, so the streak reset is driven by the verdict.
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-recover", "agent-1", "TestBot")
	session.AddUserMessage("answer the question")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "real answer") {
		t.Fatalf("expected the recovered answer, got %q", result)
	}
	if got := loop.DoneReason(); got != "" {
		t.Fatalf("recovery must NOT terminate the loop, done reason = %q", got)
	}
	var rec *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "same_route_streak_recovered" {
			rec = &obs.events[i]
		}
	}
	if rec == nil {
		t.Fatal("expected a same_route_streak_recovered event when the streak broke before termination")
	}
	if got := rec.details["prior_streak"]; got != 1 {
		t.Fatalf("prior_streak = %v, want 1", got)
	}
	if got := rec.details["break_reason"]; got != "different_skeleton" {
		t.Fatalf("break_reason = %v, want different_skeleton", got)
	}
}

// A finish_reason=length overrun with an EMPTY answer (a thinking model that spent its
// budget on reasoning_content) must be recognized as a budget overrun, recorded, and
// recovered via ONE forced-conclusion continuation — NOT mistaken for no-progress churn.
func TestLoop_LengthTruncationForcesBoundedAnswer(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "qwen3", Provider: "bundled-llama.cpp", Content: "", FinishReason: llm.FinishReasonLength},
			{Model: "qwen3", Provider: "bundled-llama.cpp", Content: "The answer is 42.", FinishReason: llm.FinishReasonStop},
		},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{LLM: mock, Tools: NewToolRegistry(), Context: NewContextBuilder(DefaultContextConfig())})
	session := NewSession("sess-len", "agent-1", "TestBot")
	session.AddUserMessage("what is the answer")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "42") {
		t.Fatalf("expected the forced answer after the length overrun, got %q", result)
	}
	if !observerSawEvent(obs, "length_truncation_no_answer") {
		t.Fatal("expected a length_truncation_no_answer event on the answerless overrun")
	}
}

// If the model overruns its budget AGAIN after being forced to conclude, the loop must
// terminate honestly (finalizeContent presents the no-answer fallback) rather than loop
// on the serial slot or fabricate an answer.
func TestLoop_LengthTruncationTerminatesHonestlyAfterRetry(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Model: "qwen3", Provider: "bundled-llama.cpp", Content: "", FinishReason: llm.FinishReasonLength},
			{Model: "qwen3", Provider: "bundled-llama.cpp", Content: "", FinishReason: llm.FinishReasonLength},
		},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{LLM: mock, Tools: NewToolRegistry(), Context: NewContextBuilder(DefaultContextConfig())})
	session := NewSession("sess-len2", "agent-1", "TestBot")
	session.AddUserMessage("what is the answer")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	if _, err := loop.Run(ctx, session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := loop.DoneReason(); got != "loop terminated: generation truncated before an answer" {
		t.Fatalf("done reason = %q, want honest length-truncation termination", got)
	}
}

// #221: A response with finish_reason=length and a tool call whose JSON arguments were cut off
// must NEVER be repaired or dispatched. The loop must record tool_call_truncated_by_length and
// tell the model in plain words that its output was cut off after N tokens and to write smaller pieces.
func TestLoop_TruncatedToolCallIsNotDispatchedAndExplainsLengthLimit(t *testing.T) {
	tool := &namedTestTool{name: "write_file"}
	reg := NewToolRegistry()
	reg.Register(tool)

	cutArgs := `{"content": "import os\n\ndef parse_config(`
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "qwen3.6",
				Provider:     "bundled-llama.cpp",
				FinishReason: llm.FinishReasonLength,
				Usage:        llm.Usage{InputTokens: 13383, OutputTokens: 3001},
				ToolCalls: []llm.ToolCall{{
					ID:   "call-cut",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "write_file",
						Arguments: cutArgs,
					},
				}},
			},
			{
				Model:        "qwen3.6",
				Provider:     "bundled-llama.cpp",
				Content:      "The write_file call was cut off by the output limit, so I stopped and prepared smaller parts for the parser refactor.",
				FinishReason: llm.FinishReasonStop,
			},
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-trunc-tc", "agent-1", "TestBot")
	session.AddUserMessage("refactor config/parser.py")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.calls != 0 {
		t.Fatalf("truncated write_file call must NOT be dispatched; called=%d", tool.calls)
	}
	if !strings.Contains(result, "smaller parts") {
		t.Fatalf("expected recovery reply, got %q", result)
	}
	if len(mock.requests) < 2 {
		t.Fatalf("expected at least 2 LLM requests, got %d", len(mock.requests))
	}
	var sawLengthNotice bool
	for _, m := range mock.requests[1].Messages {
		if strings.Contains(m.Content, "3001 tokens") &&
			strings.Contains(m.Content, "write_file") &&
			strings.Contains(m.Content, "not run") &&
			strings.Contains(m.Content, "smaller pieces") {
			sawLengthNotice = true
			break
		}
	}
	if !sawLengthNotice {
		t.Fatalf("second request must tell the model its output was cut off after 3001 tokens and to write smaller pieces; messages=%+v", mock.requests[1].Messages)
	}
	var truncEvent *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "tool_call_truncated_by_length" {
			truncEvent = &obs.events[i]
			break
		}
	}
	if truncEvent == nil {
		t.Fatal("expected tool_call_truncated_by_length event")
	}
	if truncEvent.details["tool_name"] != "write_file" {
		t.Fatalf("tool_name = %v, want write_file", truncEvent.details["tool_name"])
	}
	if truncEvent.details["argument_bytes"] != len(cutArgs) {
		t.Fatalf("argument_bytes = %v, want %d", truncEvent.details["argument_bytes"], len(cutArgs))
	}
	if truncEvent.details["output_tokens"] != 3001 {
		t.Fatalf("output_tokens = %v, want 3001", truncEvent.details["output_tokens"])
	}
}

// Negative control for #221: a complete tool call with finish_reason=tool_calls runs as before.
func TestLoop_CompleteToolCallWithToolCallsFinishReasonRunsNormally(t *testing.T) {
	tool := &namedTestTool{name: "write_file"}
	reg := NewToolRegistry()
	reg.Register(tool)

	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:        "qwen3.6",
				Provider:     "bundled-llama.cpp",
				FinishReason: llm.FinishReasonToolCalls,
				Usage:        llm.Usage{InputTokens: 1200, OutputTokens: 120},
				ToolCalls: []llm.ToolCall{{
					ID:   "call-ok",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "write_file",
						Arguments: `{"path":"config/parser.py","content":"def ok(): pass\n"}`,
					},
				}},
			},
			{
				Model:        "qwen3.6",
				Provider:     "bundled-llama.cpp",
				Content:      "Done.",
				FinishReason: llm.FinishReasonStop,
			},
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-complete-tc", "agent-1", "TestBot")
	session.AddUserMessage("write config/parser.py")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.calls != 1 {
		t.Fatalf("complete tool call should execute once; called=%d", tool.calls)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if observerSawEvent(obs, "tool_call_truncated_by_length") {
		t.Fatal("complete finish_reason=tool_calls must not emit tool_call_truncated_by_length")
	}
}

func TestToolFinishedEventDetails_RecordsReasonForDeniedStatus(t *testing.T) {
	for _, status := range []string{"denied", "denied_sandbox"} {
		details := toolFinishedEventDetails(ToolExecutionRecord{
			ToolCallID: "call-1",
			ToolName:   "write_file",
			Status:     status,
			DurationMs: 2,
			Input:      `{"content":"def"}`,
			Output:     "path argument missing",
		})
		if details["reason"] != "path argument missing" {
			t.Fatalf("status=%s: reason = %v, want %q", status, details["reason"], "path argument missing")
		}
		if details["error"] != "path argument missing" {
			t.Fatalf("status=%s: error = %v, want %q", status, details["error"], "path argument missing")
		}
		if details["tool_input"] != `{"content":"def"}` {
			t.Fatalf("status=%s: tool_input = %v, want redacted input", status, details["tool_input"])
		}
	}
}
