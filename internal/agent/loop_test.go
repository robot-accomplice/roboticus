package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestLoop_SimpleResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "Hello! How can I help?"},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("hi")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == "" {
		t.Error("expected non-empty result")
	}
	if loop.State() != StateDone {
		t.Errorf("expected done state, got %v", loop.State())
	}
}

func TestLoop_MaxTurns(t *testing.T) {
	// Return tool calls to keep the loop going.
	toolCall := llm.ToolCall{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "echo",
			Arguments: `{"message":"test"}`,
		},
	}
	mock := &mockCompleter{
		responses: make([]*llm.Response, 100),
	}
	for i := range mock.responses {
		mock.responses[i] = &llm.Response{
			Content:   "thinking...",
			ToolCalls: []llm.ToolCall{toolCall},
		}
	}

	cfg := LoopConfig{
		MaxTurns:      3,
		IdleThreshold: 10,
		LoopWindow:    100, // high window to prevent loop detection from firing before max turns
	}

	reg := NewToolRegistry()
	// Don't register echo — calls will fail with "unknown tool" but loop continues.

	deps := LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(cfg, deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("do something")

	_, err := loop.Run(context.Background(), session)
	// Hard max turn enforcement: should return ErrMaxTurns.
	if err == nil {
		t.Fatal("expected error from max turns enforcement")
	}
	if !errors.Is(err, ErrMaxTurns) {
		t.Errorf("expected ErrMaxTurns, got: %v", err)
	}

	if loop.TurnCount() > cfg.MaxTurns+1 {
		t.Errorf("expected max %d turns, got %d", cfg.MaxTurns, loop.TurnCount())
	}
}

func TestLoop_DetectsRepeatedToolCalls(t *testing.T) {
	sameCall := llm.ToolCall{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "echo",
			Arguments: `{"message":"same"}`,
		},
	}

	mock := &mockCompleter{
		responses: make([]*llm.Response, 20),
	}
	for i := range mock.responses {
		mock.responses[i] = &llm.Response{
			Content:   "still going",
			ToolCalls: []llm.ToolCall{sameCall},
		}
	}

	cfg := LoopConfig{
		MaxTurns:      20,
		IdleThreshold: 5,
		LoopWindow:    3,
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(cfg, deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("loop forever")

	_, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	reason := loop.DoneReason()
	if reason != "loop detected: repeated tool calls" {
		t.Errorf("expected loop detection, got reason: %q", reason)
	}
}

func TestLoop_ReturnsCompletedStateBeforeDeadlineCheck(t *testing.T) {
	cfg := LoopConfig{MaxLoopDuration: time.Nanosecond}
	loop := NewLoop(cfg, LoopDeps{})
	loop.state = StateDone

	session := NewSession("sess-complete-before-deadline", "agent-1", "TestBot")
	session.AddAssistantMessage("completed response", nil)
	time.Sleep(time.Millisecond)

	content, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if content != "completed response" {
		t.Fatalf("content = %q, want completed response", content)
	}
	if got := loop.DoneReason(); got != "" {
		t.Fatalf("completed state should not be overwritten by deadline reason, got %q", got)
	}
}

func TestLoop_DeadlineWithToolResultsAsksTheModelForTheReply(t *testing.T) {
	// A tool-using turn whose ReAct deadline fires before the model emits a
	// final answer must NOT collapse into an empty response: the model is asked once,
	// tools off, to write the reply from the tool results, matching the StateDone path. (Operator directive:
	// shape tool calls so there is never an empty response.)
	// Negative duration = deadline already expired by construction. A 1ns
	// deadline races the OS monotonic-clock granularity: on Windows two
	// adjacent time.Now() reads can be equal, so the deadline branch is
	// skipped and the loop dies on the unset max-turns limit instead.
	cfg := LoopConfig{MaxLoopDuration: -time.Second}
	loop := NewLoop(cfg, LoopDeps{
		LLM:     &mockCompleter{responses: []*llm.Response{{Content: "Your mentor is Dr. Priya Venkataraman."}}},
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	loop.turnCount = 2

	sess := NewSession("sess-deadline-tools", "agent-1", "TestBot")
	sess.AddToolResult("call-1", "recall_memory", "Your mentor is Dr. Priya Venkataraman", false)

	content, err := loop.Run(context.Background(), sess)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !strings.Contains(content, "Priya Venkataraman") {
		t.Fatalf("deadline bail with tool results must return the model's final reply; got %q", content)
	}
}

func TestLoop_GenuinelyEmptyResponseReportedAsFailure(t *testing.T) {
	// No content and no tool results to synthesize from: the loop must report a
	// failure rather than return an empty turn that the empty_response guard
	// silently retries to exhaustion. (Operator directive: if there is an empty
	// response, report it as a failure.)
	cfg := LoopConfig{MaxLoopDuration: -time.Second} // expired by construction (see test above)
	loop := NewLoop(cfg, LoopDeps{
		LLM:     &mockCompleter{responses: []*llm.Response{{Content: ""}}},
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	loop.turnCount = 2

	sess := NewSession("sess-deadline-empty", "agent-1", "TestBot")

	content, err := loop.Run(context.Background(), sess)
	if err == nil {
		t.Fatalf("genuinely empty response must be reported as a failure; got content=%q err=nil", content)
	}
	if !errors.Is(err, core.ErrLLM) {
		t.Fatalf("empty-response failure should wrap core.ErrLLM; got %v", err)
	}
}

func TestLoop_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately.

	mock := &mockCompleter{
		responses: []*llm.Response{{Content: "should not reach"}},
	}
	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("hi")

	_, err := loop.Run(ctx, session)
	if err == nil {
		t.Error("expected context cancellation error")
	}
}

func TestLoop_SuppressesPlaceholderContentForToolCalls(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Content: "[assistant message]",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "Done."},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("check something")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want %q", result, "Done.")
	}

	msgs := session.Messages()
	if len(msgs) < 3 {
		t.Fatalf("expected at least 3 messages, got %d", len(msgs))
	}
	if msgs[1].Role != "assistant" {
		t.Fatalf("message[1].Role = %q, want assistant", msgs[1].Role)
	}
	// The tool call itself must survive: it is what correlates the tool result that follows.
	if len(msgs[1].ToolCalls) != 1 {
		t.Fatalf("assistant tool call count = %d, want 1", len(msgs[1].ToolCalls))
	}
	// What must NOT happen is that narration becoming the turn's answer. This used to be enforced
	// by blanking the content whenever it matched a placeholder list; it is now enforced where it
	// actually matters, at the one point that chooses what the turn returns.
	if result == "[assistant message]" {
		t.Fatal("narration emitted alongside a tool call was returned as the turn's answer")
	}
}

// The same shape as the test above, taken to the exit that actually shipped turn 054fe3b7: the
// model narrates alongside a tool call and the loop then RUNS OUT before any phase produces a real
// answer, so the terminal path returns the last assistant message it can find. That message was
// never adjudicated by anything, which is why finalizeContent adjudicates it.
func TestLoop_ToolCallNarrationIsNotReturnedWhenTheLoopRunsOut(t *testing.T) {
	const narration = "Assistant content: [assistant message]\nAssistant requested tool browser_read_page with arguments {}."
	session := NewSession("sess-narration-terminal", "agent-1", "TestBot")
	session.AddUserMessage("read the page and tell me the job title")
	session.AddToolResult("call-1", "browser_read_page", "Senior Platform Engineer, Zurich", false)
	session.AddAssistantMessageWithPhase(narration, nil, "think")

	const written = "The job title is Senior Platform Engineer, in Zurich."
	loop, _ := finalReplyLoop(&llm.Response{Content: written})
	got := loop.finalizeContent(context.Background(), session)

	if got == narration {
		t.Fatal("the terminal path returned the replay narration as an answer")
	}
	if got != written {
		t.Fatalf("the narration was not replaced by the model's final reply: %q", got)
	}
}

func TestLoop_PersistsToolExecutionAndIncrementsRCACounter(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"hello"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("say hello")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-1"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if len(recorder.records) != 1 {
		t.Fatalf("records = %d, want 1", len(recorder.records))
	}
	if recorder.records[0].TurnID != "turn-1" {
		t.Fatalf("turn id = %q", recorder.records[0].TurnID)
	}
	if recorder.records[0].Status != "success" {
		t.Fatalf("status = %q, want success", recorder.records[0].Status)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_finished" {
			found = true
			if got := ev.details["tool_name"]; got != "echo" {
				t.Fatalf("tool_name = %v", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_finished event")
	}
	if got := obs.summary["tool_call_count"]; got != 1 {
		t.Fatalf("tool_call_count = %v, want 1", got)
	}
}

func TestLoop_PassesDatabaseStoreIntoToolContext(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &storeAwareTool{}
	tools := NewToolRegistry()
	tools.Register(tool)

	completer := &mockCompleter{responses: []*llm.Response{
		{
			ToolCalls: []llm.ToolCall{{
				ID:   "call-1",
				Type: "function",
				Function: llm.ToolCallFunc{
					Name:      "cron",
					Arguments: `{"action":"create","name":"quiet ticker","schedule":"*/5 * * * *","task":"heartbeat"}`,
				},
			}},
			FinishReason: "tool_calls",
		},
		{
			Content:      "Created cron job \"quiet ticker\" (schedule=*/5 * * * *)",
			FinishReason: "stop",
		},
	}}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     completer,
		Tools:   tools,
		Store:   store,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess", "agent", "Duncan")
	session.AddUserMessage("schedule quiet ticker to run heartbeat")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("loop run failed: %v", err)
	}
	if !tool.sawStore {
		t.Fatal("tool context did not receive the authoritative database store")
	}
}
