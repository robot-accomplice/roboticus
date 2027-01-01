package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestPreCallCompaction_20ToolCallsWith3000ReasoningTokensStayWithinInputBudget(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 6000
	cfg.ModelContextWindow = 32768
	cb := NewContextBuilder(cfg)

	sess := NewSession("sess-reasoning-251", "agent-1", "TestBot")
	sess.AddUserMessage("Design a capability-based security model for a multi-tenant agent platform.")

	// Simulate 20 tool-call rounds where each assistant call produced ~3,000 tokens
	// (~12,000 bytes) of reasoning and a small tool result.
	bigReasoning := strings.Repeat("thinking about security capabilities and isolation boundaries. ", 200)
	for i := 0; i < 20; i++ {
		callID := "tc-" + string(rune('a'+i))
		sess.AddAssistantMessageWithReasoning("", bigReasoning, []llm.ToolCall{{
			ID:       callID,
			Type:     "function",
			Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: `{"query":"security"}`},
		}}, "think")
		sess.AddToolResult(callID, "recall_memory", "recall_empty: no stored memory matched.", false)
	}

	l := NewLoop(DefaultLoopConfig(), LoopDeps{Context: cb})
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	req := l.buildThinkRequest(ctx, sess)
	overBudget := l.compactRequestBeforeCall(ctx, sess, 21, req)
	if overBudget {
		t.Fatalf("expected compaction to bring 20-call reasoning history within input_budget=%d, got predicted=%d",
			cb.MaxAllowedPromptTokens(), cb.PredictedPromptTokens(req))
	}
	if got := cb.PredictedPromptTokens(req); got > cb.MaxAllowedPromptTokens() {
		t.Fatalf("predicted prompt tokens = %d, exceeds max_allowed = %d", got, cb.MaxAllowedPromptTokens())
	}
}

func TestPreCallCompaction_StopsLoopWhenBudgetCannotBeReachedAndRecordsBreakdown(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 200 // impossibly small for a large irreducible system+user prompt
	cfg.ModelContextWindow = 250
	cb := NewContextBuilder(cfg)

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{Model: "m", Provider: "p", Content: "Final reply with reduced history."},
		},
	}
	l := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    NewToolRegistry(),
		Recorder: &recordingToolCallRecorder{},
		Context:  cb,
	})

	sess := NewSession("sess-overbudget-251", "agent-1", "TestBot")
	sess.AddUserMessage(strings.Repeat("Please analyze this very large prompt requirement in full detail. ", 80))

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	_, err := l.Run(ctx, sess)
	if err != nil {
		t.Fatalf("loop.Run: %v", err)
	}

	// Verify the over-budget think request was NOT sent (only the tools-off final reply call ran).
	for i, req := range mock.requests {
		if len(req.Tools) > 0 {
			t.Fatalf("request %d had tools enabled — over-budget think request must not be sent", i)
		}
	}

	foundExceeded := false
	for _, ev := range obs.events {
		if ev.eventType == "pre_call_budget_exceeded" {
			foundExceeded = true
			if _, ok := ev.details["parts_before"]; !ok {
				t.Fatalf("pre_call_budget_exceeded missing parts_before: %+v", ev.details)
			}
			if _, ok := ev.details["parts_after"]; !ok {
				t.Fatalf("pre_call_budget_exceeded missing parts_after: %+v", ev.details)
			}
		}
	}
	if !foundExceeded {
		t.Fatal("expected pre_call_budget_exceeded diagnostic event")
	}
}
