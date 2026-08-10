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
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "[agent message]"},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Here is the real answer."},
		},
	}
	cfg := DefaultLoopConfig()
	cfg.MaxSameRouteNoProgress = 2
	loop := NewLoop(cfg, LoopDeps{
		// The churning route produces a draft that is not an answer; the recovery turn produces one
		// that is. Scripted in that order, so the streak reset is driven by the verdict.
		DraftJudge: &scriptedJudge{verdicts: []bool{false, true}},
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), LLM: mock, Tools: NewToolRegistry(), Context: NewContextBuilder(DefaultContextConfig())})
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), LLM: mock, Tools: NewToolRegistry(), Context: NewContextBuilder(DefaultContextConfig())})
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
