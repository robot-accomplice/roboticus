// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestLoop_ReflectionRequestLogIsDebugOnly(t *testing.T) {
	src, err := os.ReadFile("loop_reflect.go")
	if err != nil {
		t.Fatalf("read loop_reflect.go: %v", err)
	}
	text := string(src)

	msgIdx := strings.Index(text, "Msg(\"agent loop: sending reflection request\")")
	if msgIdx < 0 {
		t.Fatalf("reflection request lifecycle log marker missing")
	}
	blockStart := strings.LastIndex(text[:msgIdx], "log.")
	if blockStart < 0 || !strings.HasPrefix(text[blockStart:], "log.Debug().") {
		t.Fatalf("reflection request lifecycle log should remain debug-only")
	}
	logBlock := text[blockStart:msgIdx]
	if strings.Contains(logBlock, "log.Info().") {
		t.Fatalf("reflection request lifecycle log must not be emitted at info level")
	}
}

func TestLoop_ReflectionLogsCarryStableLLMField(t *testing.T) {
	src, err := os.ReadFile("loop_reflect.go")
	if err != nil {
		t.Fatalf("read loop_reflect.go: %v", err)
	}
	text := string(src)
	for _, marker := range []string{
		"Msg(\"agent loop: sending reflection request\")",
		"Msg(\"agent loop: reflection response received\")",
		"Str(\"llm\", routeForInferenceOutcome(req.Model, \"\", \"\"))",
		"route := routeForInferenceOutcome(req.Model, resp.Provider, resp.Model)",
		"Str(\"llm\", route)",
		"Str(\"provider\", resp.Provider)",
	} {
		if !strings.Contains(text, marker) {
			t.Fatalf("reflection log contract missing marker %q", marker)
		}
	}
}

func TestLoop_RetriesPlaceholderOnlyFinalResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "[assistant message]"},
			{Content: "Actual answer."},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("what's new?")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Actual answer." {
		t.Fatalf("result = %q, want %q", result, "Actual answer.")
	}

	msgs := session.Messages()
	if len(msgs) != 2 {
		t.Fatalf("message count = %d, want 2", len(msgs))
	}
	if msgs[1].Content != "Actual answer." {
		t.Fatalf("assistant content = %q, want %q", msgs[1].Content, "Actual answer.")
	}
}

func TestLoop_RetriesAgentMessagePlaceholderOnlyFinalResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "[agent message]"},
			{Content: "Actual answer."},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("create the note")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Actual answer." {
		t.Fatalf("result = %q, want %q", result, "Actual answer.")
	}
}

func TestLoop_RetriesPromissoryOnlyDirectExecutionResponse(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "Let me check what's inside the workspace right now."},
			{Content: "42"},
		},
	}

	deps := LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("Count markdown files recursively in the workspace and return only the number.")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	session.SetTurnEnvelopePolicy("standard", "focused_inspection", "test")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "42" {
		t.Fatalf("result = %q, want %q", result, "42")
	}

	msgs := session.Messages()
	if len(msgs) != 2 {
		t.Fatalf("message count = %d, want 2", len(msgs))
	}
	if strings.Contains(strings.ToLower(msgs[1].Content), "let me check") {
		t.Fatalf("promissory filler leaked into history: %q", msgs[1].Content)
	}
}

func TestSynthesizeFromToolResults_ConvertsBlockedArtifactWriteErrorIntoOperatorFacingBlocker(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{})
	session := NewSession("sess-artifact-blocker-synth", "agent-1", "TestBot")
	session.AddUserMessage("write the dossier to /private/roboticus-soak-denied-vault")
	session.AddToolResult("call-1", "obsidian_write", "error: vault_path must be an explicit allowed absolute path: absolute paths must be in allowed_paths list", true)

	got := loop.synthesizeFromToolResults(session)
	if !strings.Contains(strings.ToLower(got), "could not be created") {
		t.Fatalf("synthesized blocker = %q, want operator-facing blocked-write explanation", got)
	}
	if !strings.Contains(strings.ToLower(got), "no verified write was completed") {
		t.Fatalf("synthesized blocker = %q, want explicit unverified-write statement", got)
	}
	if strings.HasPrefix(strings.TrimSpace(got), "Error:") {
		t.Fatalf("synthesized blocker leaked raw error prefix: %q", got)
	}
}

func TestScrubControlSentinels_RemovesInlineSentinelText(t *testing.T) {
	got := scrubControlSentinels("Useful prefix. CONTINUE_EXECUTION parse the retrieved HTML")
	if got != "Useful prefix." {
		t.Fatalf("scrubControlSentinels() = %q, want prefix only", got)
	}
}

func TestLoop_ReflectOverlayIsCompactWithFactsFromHistory(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-totof-sections", "agent-1", "TestBot")
	session.AddUserMessage("invoke echo")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	refReq := mock.requests[1]
	// Post-RCA-#1 (Render-2), the reflect overlay is COMPACT: the finalization
	// instruction (and any open issues) only. The TASK / AUTHORITATIVE OBSERVED RESULTS
	// / KEY TOOL OUTCOMES sections are NOT restated — they duplicate the full
	// conversation history the request already carries above (msg7≈msg2 prefill dedup).
	var overlay string
	for i := len(refReq.Messages) - 1; i >= 0; i-- {
		m := refReq.Messages[i]
		if m.Role == "system" && strings.Contains(m.Content, "FINALIZATION INSTRUCTION") {
			overlay = m.Content
			break
		}
	}
	if overlay == "" {
		t.Fatal("no trailing reflect overlay (finalization instruction) found (R-AGENT-199)")
	}
	for _, banned := range []string{"TASK\n", "AUTHORITATIVE OBSERVED RESULTS", "KEY TOOL OUTCOMES"} {
		if strings.Contains(overlay, banned) {
			t.Fatalf("compact reflect overlay must NOT restate %q — it duplicates the conversation history\n---\n%s", banned, overlay)
		}
	}
	// The facts must still reach the model: the tool result stays in the conversation
	// history the reflect request carries (the overlay points the model there).
	foundToolResult := false
	for _, m := range refReq.Messages {
		if m.Role == "tool" {
			foundToolResult = true
			break
		}
	}
	if !foundToolResult {
		t.Fatal("reflect request must still carry the tool results in history (the facts source after the overlay trim)")
	}
}

func TestLoop_ReflectStillUsesSynthesizeFallbackOnEmptyContent(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: ""},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-synth-fallback-pin", "agent-1", "TestBot")
	session.AddUserMessage("run the tool and summarize the result")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(result) != "hello" {
		t.Fatalf("result = %q, want observed tool evidence (R-AGENT-200)", result)
	}
	if session.LastAssistantPhase() != "reflect" {
		t.Fatalf("phase = %q, want reflect", session.LastAssistantPhase())
	}
}
