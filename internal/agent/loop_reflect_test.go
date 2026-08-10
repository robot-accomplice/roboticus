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

// A draft the answer judge rejects must not be committed, and the loop must spend a retry on it
// rather than shipping it. This replaces TestLoop_RetriesPlaceholderOnlyFinalResponse and
// TestLoop_RetriesAgentMessagePlaceholderOnlyFinalResponse, which were the same test twice: they
// differed only in whether the draft said "[assistant message]" or "[agent message]", two entries
// from the removed placeholder list. Keeping both would have kept that enumeration alive in the
// suite, where it would have gone on passing for a draft the list happened to name and failing to
// notice every one it did not -- which is how turn 054fe3b7 shipped.
func TestLoop_RetriesDraftTheJudgeRejectsAsAnswer(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{Content: "Assistant content: [assistant message]\nAssistant requested tool browser_read_page with arguments {}."},
			{Content: "Actual answer."},
		},
	}

	deps := LoopDeps{
		// The first draft is not an answer, the second is. Scripted rather than derived from the
		// text, so this test cannot be satisfied by re-introducing a matcher.
		DraftJudge: &scriptedJudge{verdicts: []bool{false, true}},
		LLM:        mock,
		Tools:      NewToolRegistry(),
		Context:    NewContextBuilder(DefaultContextConfig()),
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
	if got := rejection["disposition"]; got != "retried_with_tools_live" {
		t.Fatalf("disposition = %v, want retried_with_tools_live", got)
	}
	if got := rejection["judge_wired"]; got != true {
		t.Fatalf("judge_wired = %v, want true", got)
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

func TestSynthesizeFromToolResults_ConvertsBlockedArtifactWriteErrorIntoOperatorFacingBlocker(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything()})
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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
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

	// Post-fix flow: think(tool) -> act -> think(empty) -> reflect finalizer (empty) -> synthesize from
	// tool evidence. The extra think turn (tools live, for chaining) consumes one response before reflect,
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
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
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
