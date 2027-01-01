// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
	"roboticus/internal/session"
)

func TestLoop_ReflectionRequestLogIsDebugOnlyAndCarriesStableLLMField(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
	defer func() { log.Logger = prev }()

	sess := NewSession("sess-log-req", "agent-1", "TestBot")
	req := &llm.Request{
		Model:    "openai/gpt-4o",
		Messages: []llm.Message{{Role: "user", Content: "check status"}},
	}
	logReflectRequest(1, sess, session.TOTOF{}, req)

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("parse reflection request log JSON: %v (raw=%q)", err, buf.String())
	}
	if entry["level"] != "debug" {
		t.Fatalf("reflection request log level = %v, want debug", entry["level"])
	}
	if entry["llm"] != "openai/gpt-4o" {
		t.Fatalf("reflection request log llm = %v, want openai/gpt-4o", entry["llm"])
	}
}

func TestLoop_ReflectionResponseLogCarriesStableLLMAndProviderFields(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
	defer func() { log.Logger = prev }()

	sess := NewSession("sess-log-resp", "agent-1", "TestBot")
	resp := &llm.Response{
		Provider:     "openai",
		Model:        "gpt-4o",
		Content:      "All checks passed.",
		FinishReason: "stop",
	}
	route := routeForInferenceOutcome("openai/gpt-4o", resp.Provider, resp.Model)
	logReflectResponse(1, sess, route, resp)

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("parse reflection response log JSON: %v (raw=%q)", err, buf.String())
	}
	if entry["level"] != "info" {
		t.Fatalf("reflection response log level = %v, want info", entry["level"])
	}
	if entry["llm"] != "openai/gpt-4o" {
		t.Fatalf("reflection response log llm = %v, want openai/gpt-4o", entry["llm"])
	}
	if entry["provider"] != "openai" {
		t.Fatalf("reflection response log provider = %v, want openai", entry["provider"])
	}
}

// A draft that echoes the engine's tool-history replay grammar with no real tool call must not be
// committed, and the loop must spend a retry on it rather than shipping it: turn 054fe3b7 shipped
// exactly this draft to a user who asked for a job title. The answer judge used to catch it; the
// judge is deleted, and the engine recognises its own grammar instead. This replaces TestLoop_RetriesPlaceholderOnlyFinalResponse and
// TestLoop_RetriesAgentMessagePlaceholderOnlyFinalResponse, which were the same test twice: they
// differed only in whether the draft said "[assistant message]" or "[agent message]", two entries
// from the removed placeholder list. Keeping both would have kept that enumeration alive in the
// suite, where it would have gone on passing for a draft the list happened to name and failing to
// notice every one it did not -- which is how turn 054fe3b7 shipped.
func TestLoop_RetriesReplayTranscriptDraft(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "Assistant content: [assistant message]\nAssistant requested tool browser_read_page with arguments {}."},
			{Content: "Actual answer."},
		},
	}

	deps := LoopDeps{
		// The first draft is a replay echo, the second is a real answer.
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("what's new?")

	obs := &recordingObserver{}
	result, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Actual answer." {
		t.Fatalf("result = %q, want %q", result, "Actual answer.")
	}

	msgs := session.Messages()
	if len(msgs) != 2 {
		t.Fatalf("message count = %d, want 2 (the rejected draft must never be committed)", len(msgs))
	}
	if msgs[1].Content != "Actual answer." {
		t.Fatalf("assistant content = %q, want %q", msgs[1].Content, "Actual answer.")
	}

	// The rejection must leave a trail. Without it the only trace of a discarded draft is one extra
	// inference, indistinguishable from the model simply taking another pass -- and that ambiguity
	// is what made the originating defect expensive to diagnose.
	var rejection map[string]any
	for _, ev := range obs.events {
		if ev.eventType == "draft_rejected_as_answer" {
			rejection = ev.details
		}
	}
	if rejection == nil {
		t.Fatal("no draft_rejected_as_answer event recorded for the discarded draft")
	}
	if got := rejection["disposition"]; got != string(dispositionRetriedReplayTranscript) {
		t.Fatalf("disposition = %v, want %s", got, dispositionRetriedReplayTranscript)
	}
}

// (removed) TestLoop_RetriesPlaceholderOnlyFinalResponse and
// TestLoop_RetriesAgentMessagePlaceholderOnlyFinalResponse: the same test twice, differing only in
// whether the draft read "[assistant message]" or "[agent message]" — two entries from the
// isPlaceholderAssistantContent list. They are replaced by
// TestLoop_RetriesDraftTheJudgeRejectsAsAnswer above, which asserts the retry on the judge's
// VERDICT. A per-phrasing test is the suite-side form of the defect: it passes for the drafts the
// list happened to name and stays silent on every one it did not.

// (removed) TestLoop_RetriesPromissoryOnlyDirectExecutionResponse: it asserted the
// isPromissoryAssistantContent phrase-matcher retry — a guard the multi-step-chaining RCA identified
// as the failing continuation detector and that the design vote (D3) removed. Promissory phrasing is
// no longer string-matched; continuation is handled by shaping (tools live after a tool observation)
// and the structured evidence gates, with answer fidelity proven by the batched end-soak.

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

	// Post-fix flow: think(tool) -> act -> think(empty) -> reflect finalizer. The reflect request is
	// therefore the THIRD request; an empty post-tool think routes to reflect (a non-empty think would
	// finalize directly without a reflect pass).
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

	session := NewSession("sess-totof-sections", "agent-1", "TestBot")
	session.AddUserMessage("invoke echo")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	refReq := mock.requests[2]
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
	// The facts must still reach the model: tools-off requests fold tool results into a
	// system evidence block (KOP-499) so the normalizer never emits a replay transcript.
	foundToolResult := false
	for _, m := range refReq.Messages {
		if m.Role == "system" && strings.Contains(m.Content, toolsOffEvidenceHeader) && strings.Contains(m.Content, "[echo]") {
			foundToolResult = true
			break
		}
	}
	if !foundToolResult {
		t.Fatal("reflect request must still carry the tool results in its evidence block")
	}
}

func TestLoop_ReflectEmptyAsksTheModelForTheFinalReply(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	// Post-fix flow: think(tool) -> act -> think(empty) -> reflect finalizer (empty) -> final-reply
	// call (requestFinalReply), where the model writes the reply. The extra think turn (tools live, for chaining) consumes one response before reflect,
	// so an empty answer is scripted for BOTH the post-tool think and the reflect pass.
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
			{Content: ""},
			{Content: "The tool returned hello."},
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
	if result != "The tool returned hello." {
		t.Fatalf("result = %q, want the model's final reply, not raw tool output", result)
	}
	if session.LastAssistantPhase() != "reflect" {
		t.Fatalf("phase = %q, want reflect", session.LastAssistantPhase())
	}
}
