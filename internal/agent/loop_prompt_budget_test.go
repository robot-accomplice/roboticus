package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func totalMessageChars(msgs []llm.Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content)
	}
	return n
}

// Required test 1 (KOP-498): Build a session whose real prompt exceeds input_budget
// while the session-only estimate stays below it. Assert that roboticus compacts before
// the call is sent.
func TestLoop_CompactsBeforeCallWhenRealPromptExceedsInputBudget(t *testing.T) {
	const contextWindow = 16384
	const inputBudget = 12288 // 0.75 * 16384

	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = contextWindow
	cfg.InputBudgetFraction = 0.75
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("You are a helpful assistant.")

	// Tool returns ~2,000 tokens (6,000 chars at 3 chars/token).
	toolPayload := strings.Repeat("finding detail alpha beta gamma ", 188)
	reg := NewToolRegistry()
	reg.Register(&namedTestTool{name: "lookup_records", output: toolPayload})

	// Simulate provider reporting 11,200 prompt tokens on call 1 (representing ~9,500
	// unestimated tokens from system prompt, memory, overlays, and tool schemas).
	// After lookup_records returns ~2,000 tokens, the session-only estimate is still
	// ~3,000 tokens (well below 12,288), while the real prompt would be ~13,200 > 12,288.
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "nemotron-3-30b",
				Provider:     "bundled-llama.cpp",
				FinishReason: llm.FinishReasonToolCalls,
				ToolCalls: []llm.ToolCall{{
					ID:       "call-1",
					Type:     "function",
					Function: llm.ToolCallFunc{Name: "lookup_records", Arguments: `{}`},
				}},
				Usage: llm.Usage{InputTokens: 11200, OutputTokens: 32},
			},
			{
				Model:        "nemotron-3-30b",
				Provider:     "bundled-llama.cpp",
				Content:      "Here is the summary.",
				FinishReason: llm.FinishReasonStop,
				Usage:        llm.Usage{InputTokens: 9800, OutputTokens: 20},
			},
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: cb,
	})

	sess := NewSession("sess-kop498-real-budget", "agent-1", "TestBot")
	sess.AddUserMessage("Earlier question: " + strings.Repeat("context ", 150))
	sess.AddAssistantMessage("Earlier detailed reply: "+strings.Repeat("explanation ", 300), nil)
	sess.AddUserMessage("Look up the records and summarize.")

	// Verify test setup: session-only estimate before call 2 stays well below inputBudget.
	sessionOnlyTokens := cb.sumMessageTokens(sess.Messages()) + cb.estimateTokens(toolPayload)
	if sessionOnlyTokens >= inputBudget {
		t.Fatalf("test setup invalid: session-only estimate %d must be below input_budget %d", sessionOnlyTokens, inputBudget)
	}

	result, err := loop.Run(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "summary") {
		t.Fatalf("expected final answer, got %q", result)
	}
	if len(mock.requests) != 2 {
		t.Fatalf("expected 2 LLM calls, got %d", len(mock.requests))
	}

	call1Tokens := cb.sumMessageTokens(mock.requests[0].Messages)
	call2Tokens := cb.sumMessageTokens(mock.requests[1].Messages)
	unestimatedOverhead := 11200 - call1Tokens
	predictedCall2 := call2Tokens + unestimatedOverhead
	if predictedCall2 > inputBudget {
		t.Fatalf("call 2 was NOT compacted before sending: predicted real prompt = %d tokens (call2_est=%d + overhead=%d) exceeds input_budget %d",
			predictedCall2, call2Tokens, unestimatedOverhead, inputBudget)
	}
}

// Required test 2 (KOP-498): Assert that a call is never sent when
// prompt + reserved_output > context_window.
func TestLoop_NeverSendsCallExceedingContextWindowMinusReservedOutput(t *testing.T) {
	const contextWindow = 16384
	reservedOutput := llm.ReservedOutputTokens(contextWindow)
	maxAllowedPrompt := contextWindow - reservedOutput // 13568
	// Simulate 9,000 unestimated provider tokens (system template, memory, tool schemas).
	const unestimatedTokens = 9000

	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = contextWindow
	// Even if InputBudgetFraction is overly generous (0.95 -> 15564), the hard
	// context_window - reserved_output ceiling must prevent sending an over-window prompt.
	cfg.InputBudgetFraction = 0.95
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("You are a helpful assistant.")

	reg := NewToolRegistry()
	reg.Register(&namedTestTool{name: "fetch_chunk_1", output: strings.Repeat("chunk1 alpha beta gamma delta ", 220)}) // ~2,200 tokens
	reg.Register(&namedTestTool{name: "fetch_chunk_2", output: strings.Repeat("chunk2 epsilon zeta eta theta ", 220)}) // ~2,200 tokens
	reg.Register(&namedTestTool{name: "fetch_chunk_3", output: strings.Repeat("chunk3 iota kappa lambda mu nu ", 220)}) // ~2,200 tokens

	toolNames := []string{"fetch_chunk_1", "fetch_chunk_2", "fetch_chunk_3"}
	var observedPrompts []int
	callNum := 0
	completer := &dynamicBudgetCompleter{
		onComplete: func(req *llm.Request) (*llm.Response, error) {
			callNum++
			realPrompt := cb.sumMessageTokens(req.Messages) + unestimatedTokens
			observedPrompts = append(observedPrompts, realPrompt)
			if callNum <= len(toolNames) {
				return &llm.Response{
					Model:        "nemotron-3-30b",
					Provider:     "bundled-llama.cpp",
					FinishReason: llm.FinishReasonToolCalls,
					ToolCalls: []llm.ToolCall{{
						ID:       "call-" + toolNames[callNum-1],
						Type:     "function",
						Function: llm.ToolCallFunc{Name: toolNames[callNum-1], Arguments: `{}`},
					}},
					Usage: llm.Usage{InputTokens: realPrompt, OutputTokens: 32},
				}, nil
			}
			return &llm.Response{
				Model:        "nemotron-3-30b",
				Provider:     "bundled-llama.cpp",
				Content:      "All chunks processed.",
				FinishReason: llm.FinishReasonStop,
				Usage:        llm.Usage{InputTokens: realPrompt, OutputTokens: 24},
			}, nil
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     completer,
		Tools:   reg,
		Context: cb,
	})

	sess := NewSession("sess-kop498-window-reserve", "agent-1", "TestBot")
	sess.AddUserMessage("Prior turn question: " + strings.Repeat("history ", 200))
	sess.AddAssistantMessage("Prior turn answer: "+strings.Repeat("analysis ", 400), nil)
	sess.AddUserMessage("Fetch all three chunks and report.")

	if _, err := loop.Run(context.Background(), sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(observedPrompts) < 3 {
		t.Fatalf("expected at least 3 calls, got %d", len(observedPrompts))
	}
	// Call 1 establishes the provider's measured unestimated overhead; every subsequent
	// call (and any call whose own estimate already exceeds the ceiling) must respect
	// prompt + reserved_output <= context_window.
	for i := 1; i < len(observedPrompts); i++ {
		if observedPrompts[i]+reservedOutput > contextWindow {
			t.Errorf("call %d sent prompt=%d tokens; prompt + reserved_output (%d) = %d > context_window (%d) (max allowed = %d)",
				i+1, observedPrompts[i], reservedOutput, observedPrompts[i]+reservedOutput, contextWindow, maxAllowedPrompt)
		}
	}
}

// Required test 3 (KOP-498): After one finish_reason=length truncation, assert that
// the next call has a smaller prompt.
func TestLoop_LengthTruncationCompactsBeforeNextCall(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("You are a helpful assistant.")

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "nemotron-3-30b",
				Provider:     "bundled-llama.cpp",
				Content:      "",
				FinishReason: llm.FinishReasonLength,
				Usage:        llm.Usage{InputTokens: 15800, OutputTokens: 512},
			},
			{
				Model:        "nemotron-3-30b",
				Provider:     "bundled-llama.cpp",
				Content:      "The answer is 42.",
				FinishReason: llm.FinishReasonStop,
				Usage:        llm.Usage{InputTokens: 7300, OutputTokens: 20},
			},
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: cb,
	})

	sess := NewSession("sess-kop498-length-compact", "agent-1", "TestBot")
	sess.AddUserMessage("First question: " + strings.Repeat("alpha ", 150))
	sess.AddAssistantMessage("First detailed response: "+strings.Repeat("beta ", 300), nil)
	sess.AddUserMessage("Second question: " + strings.Repeat("gamma ", 150))
	sess.AddAssistantMessage("Second detailed response: "+strings.Repeat("delta ", 300), nil)
	sess.AddUserMessage("What is the final answer?")

	result, err := loop.Run(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "42") {
		t.Fatalf("expected final answer 42, got %q", result)
	}
	if len(mock.requests) != 2 {
		t.Fatalf("expected 2 LLM calls, got %d", len(mock.requests))
	}

	call1Chars := totalMessageChars(mock.requests[0].Messages)
	call2Chars := totalMessageChars(mock.requests[1].Messages)
	if call2Chars >= call1Chars {
		t.Fatalf("after length truncation, call 2 prompt was NOT smaller than call 1 (call1=%d chars, call2=%d chars)",
			call1Chars, call2Chars)
	}
}

type dynamicBudgetCompleter struct {
	onComplete func(req *llm.Request) (*llm.Response, error)
}

func (d *dynamicBudgetCompleter) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	return d.onComplete(req)
}

func (d *dynamicBudgetCompleter) Stream(_ context.Context, _ *llm.Request) (<-chan llm.StreamChunk, <-chan error) {
	ch := make(chan llm.StreamChunk)
	errs := make(chan error)
	close(ch)
	close(errs)
	return ch, errs
}

// KOP-401: request_approx_tokens recorded on turn diagnostics must reflect the full
// assembled request (system prompt, history, and tool schemas), not just session messages.
func TestLoop_RecordsFullAssembledRequestApproxTokens(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt(strings.Repeat("system instruction ", 300)) // ~1,900 tokens
	cb.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "lookup",
			Description: strings.Repeat("detailed tool description ", 80), // ~700 tokens
			Parameters:  []byte(`{"type":"object","properties":{"q":{"type":"string"}}}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Model:        "nemotron-3-30b",
			Provider:     "bundled-llama.cpp",
			Content:      "Done.",
			FinishReason: llm.FinishReasonStop,
			Usage:        llm.Usage{InputTokens: 2700, OutputTokens: 10},
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{LLM: mock, Tools: NewToolRegistry(), Context: cb})
	sess := NewSession("sess-kop401-metering", "agent-1", "TestBot")
	sess.AddUserMessage("hi")
	obs := &recordingObserver{}

	if _, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, ok := obs.summary["request_approx_tokens"].(int)
	if !ok {
		t.Fatalf("request_approx_tokens summary field missing or wrong type: %T (%v)", obs.summary["request_approx_tokens"], obs.summary["request_approx_tokens"])
	}
	sessionOnly := cb.sumMessageTokens(sess.Messages())
	if got <= sessionOnly+1500 {
		t.Fatalf("request_approx_tokens = %d, want full request estimate including system prompt and tool schemas (session-only = %d)", got, sessionOnly)
	}
}
