package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/llm"
)

// RECORDED 2026-12-08, turn cf9d12b2: the user asked for monitoring changes, the loop ended after a
// list_mail_folders call with no answer from the model, and the framework sent the joined tool output
// ("64 folder(s): - Trash ...") as the reply. The framework must never write the reply: when the turn
// has no answer, the model is asked once, with tools off, to write it from the turn's record.
const recordedFolderList = "64 folder(s):\n- Trash (\\Trash)\n- Labels/SmartWave\n- Labels/Deliveries\n- Spam (\\Junk)"

func finalReplyLoop(responses ...*llm.Response) (*Loop, *requestCapturingCompleter) {
	llmc := &requestCapturingCompleter{responses: responses}
	return NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM: llmc, Tools: NewToolRegistry(), Context: NewContextBuilder(DefaultContextConfig()),
	}), llmc
}

func sessionEndedAfterFolderList() *Session {
	s := NewSession("sess-cf9d12b2", "agent-1", "TestBot")
	s.AddUserMessage("Don't tell me you didn't find them. Just tell me when you do. Also every ten minutes is too frequent.")
	s.AddToolResult("call-0", "list_mail_folders", recordedFolderList, false)
	return s
}

func TestFinalizeContent_ModelWritesTheReplyWhenTheTurnHasNone(t *testing.T) {
	const reply = "I changed the monitor to hourly, and it will only message you when a new PayrollPlus email arrives."
	l, llmc := finalReplyLoop(&llm.Response{Content: reply})

	got := l.finalizeContent(context.Background(), sessionEndedAfterFolderList())

	if got != reply {
		t.Fatalf("reply = %q, want the model's own text", got)
	}
	if len(llmc.requests) != 1 {
		t.Fatalf("model calls = %d, want exactly one final-reply call", len(llmc.requests))
	}
	req := llmc.requests[0]
	if len(req.Tools) != 0 {
		t.Errorf("the final-reply call offered %d tools; it must be tools-off so the model writes the reply", len(req.Tools))
	}
	if !requestCarries(req, "Final reply mode") {
		t.Error("the final-reply call does not carry the final-reply instruction")
	}
}

// With no usable model reply the turn fails ("" goes to the pipeline's failure path). The tool output
// is never sent in its place, and neither is any fixed sentence.
func TestFinalizeContent_NoModelReplyFailsInsteadOfSendingToolOutput(t *testing.T) {
	for name, resps := range map[string][]*llm.Response{
		"empty":          {{Content: ""}},
		"machine output": {{Content: "### Ran Playwright code\n[ref=e2]"}, {Content: "### Ran Playwright code\n[ref=e2]"}},
	} {
		l, _ := finalReplyLoop(resps...)
		if got := l.finalizeContent(context.Background(), sessionEndedAfterFolderList()); got != "" {
			t.Errorf("%s: reply = %q, want \"\" so the turn fails", name, got)
		}
	}
}

// The stale-echo defect (2026-08-12): with nothing produced this turn, the PREVIOUS turn's answer
// shipped as this one's. It must not, whatever the final-reply call returns.
func TestFinalizeContent_NeverReturnsThePriorTurnsAnswer(t *testing.T) {
	s := NewSession("sess-unanswered", "agent-1", "TestBot")
	s.AddUserMessage("Name a color.")
	s.AddAssistantMessage("Blue.", nil)
	s.AddUserMessage("Greet me briefly.")
	l, _ := finalReplyLoop(&llm.Response{Content: ""})

	if got := l.finalizeContent(context.Background(), s); got != "" {
		t.Fatalf("reply = %q, want \"\": the prior turn's answer must not ship as this turn's", got)
	}
}

// A refused tool call is the fact the reader needs (turn c10f45f6 hid a 900 s approval timeout). The
// framework no longer states it; the model must receive it so the model states it.
func TestFinalizeContent_FinalReplyCallCarriesTheRefusal(t *testing.T) {
	l, llmc := finalReplyLoop(&llm.Response{Content: "send_email was not approved in time, so the email was not sent."})
	l.rememberApprovalRefusal("send_email", policy.ApprovalTimedOut)
	s := NewSession("sess-gate-refusal", "agent-1", "TestBot")
	s.AddUserMessage("send the email")
	s.AddToolResult("call-0", "send_email", "Tool send_email was not approved by the operator; it did not run.", true)

	l.finalizeContent(context.Background(), s)

	if len(llmc.requests) != 1 || !requestCarries(llmc.requests[0], "REFUSED IN THIS TURN") {
		t.Fatal("the final-reply call does not tell the model which call was refused")
	}
}

// One extra call at most per turn: a second terminal path in the same turn must not ask again.
func TestFinalizeContent_AsksForTheFinalReplyAtMostOncePerTurn(t *testing.T) {
	l, llmc := finalReplyLoop(&llm.Response{Content: ""}, &llm.Response{Content: "late"})
	s := sessionEndedAfterFolderList()
	l.finalizeContent(context.Background(), s)
	l.finalizeContent(context.Background(), s)
	if len(llmc.requests) != 1 {
		t.Fatalf("model calls = %d, want 1", len(llmc.requests))
	}
}

// KOP-488: mid-loop planning narration attached to a tool-call message ("I'll inspect the
// workspace...") is not an answer. When the loop terminates early (repeat detector or length
// truncation), finalizeContent must not ship that narration — it must ask the model once with
// tools off to write a real reply from the turn's tool results.
func TestFinalizeContent_DoesNotShipMidLoopToolCallNarration(t *testing.T) {
	const finalReply = "I created the daily cron job and verified the workspace status."
	l, llmc := finalReplyLoop(&llm.Response{Content: finalReply})

	s := NewSession("sess-kop-488", "agent-1", "TestBot")
	s.AddUserMessage("Create the daily cron job and report back.")
	s.AddAssistantMessage("I'll inspect the workspace and check the existing tools first.", []llm.ToolCall{
		{ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "cron", Arguments: `{"action":"create"}`}},
	})
	s.AddToolResult("call-1", "cron", `{"id":"job-1","status":"created"}`, false)

	got := l.finalizeContent(context.Background(), s)
	if got != finalReply {
		t.Fatalf("reply = %q, want %q (mid-loop tool-call narration must not ship as final answer)", got, finalReply)
	}
	if len(llmc.requests) != 1 {
		t.Fatalf("model calls = %d, want 1 tools-off final-reply call", len(llmc.requests))
	}
	if len(llmc.requests[0].Tools) != 0 {
		t.Errorf("final-reply call offered %d tools, want 0", len(llmc.requests[0].Tools))
	}
}

// KOP-488: on a single-turn tool loop that overflows n_ctx, compactRequestOnOverflow must
// compact older current-turn tool results while preserving the newest tool result.
func TestCompactRequestOnOverflow_CompactsSingleTurnToolResults(t *testing.T) {
	bigOld := strings.Repeat("old workspace discovery output line\n", 200)
	bigNew := strings.Repeat("newest tool output line\n", 100)
	msgs := []llm.Message{
		{Role: "system", Content: "System prompt."},
		{Role: "user", Content: "Inspect the workspace and summarize."},
		{Role: "assistant", Content: "Checking.", ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: "tool", Name: "list_directory", Content: bigOld},
		{Role: "assistant", Content: "Reading file.", ToolCalls: []llm.ToolCall{{ID: "c2"}}},
		{Role: "tool", Name: "read_file", Content: bigNew},
	}

	compacted, before, after := compactRequestOnOverflow(msgs)
	if compacted == nil {
		t.Fatal("expected single-turn tool loop overflow to compact, got nil")
	}
	if after >= before {
		t.Fatalf("expected token count to shrink: before=%d after=%d", before, after)
	}
	if compacted[3].Content != overflowCompactedToolStub {
		t.Errorf("older tool result should be stubbed, got len=%d", len(compacted[3].Content))
	}
	if compacted[5].Content != bigNew {
		t.Errorf("newest tool result should be preserved intact")
	}
}

func requestCarries(req *llm.Request, text string) bool {
	for _, m := range req.Messages {
		if strings.Contains(m.Content, text) {
			return true
		}
	}
	return false
}

// Required test 1 (KOP-499): A tools-off final-reply request for a session with tool calls
// must not contain "Assistant requested tool " or "Tool result from " as conversation turns,
// even after OpenAI provider message normalization with DisableStructuredToolHistory=true.
func TestBuildToolsOffRequest_NoReplayTranscriptInConversationTurns(t *testing.T) {
	l, _ := finalReplyLoop()
	s := NewSession("sess-kop-499-wire", "agent-1", "TestBot")
	s.AddUserMessage("Refactor the configuration parser.")
	s.AddAssistantMessage("Checking tools.", []llm.ToolCall{{
		ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "get_tool_list", Arguments: `{}`},
	}})
	s.AddToolResult("call-1", "get_tool_list", "Available tools (39): read_file, write_file", false)

	req := l.buildToolsOffRequest(context.Background(), s, finalReplyInstruction, s.BuildTOTOF(finalReplyInstruction))
	if len(req.Tools) != 0 {
		t.Fatalf("tools-off request must have 0 tools, got %d", len(req.Tools))
	}
	norm := llm.NewToolMessageNormalizationFactory().NormalizeProviderMessages(llm.ProviderMessageNormalizationInput{
		Format:                       llm.FormatOpenAI,
		Messages:                     req.Messages,
		DisableStructuredToolHistory: true,
	})
	for i, m := range norm.Messages {
		content, _ := m["content"].(string)
		if strings.Contains(content, "Assistant requested tool ") || strings.Contains(content, "Tool result from ") {
			t.Errorf("wire message %d (%v) contains replay transcript grammar: %q", i, m["role"], content)
		}
	}
	if !requestCarries(req, "Available tools (39)") {
		t.Error("collapsed evidence block must still carry the tool result content for the model")
	}
}

// Required test 2 (KOP-499): Replay the recorded turn (get_tool_list x3, then repeat stop)
// against a stub model that copies the transcript format on its first final reply. Assert
// that the turn ends with a readable answer and records the recovery, not turn_failed.
func TestLoop_RepeatStopFinalReplyRecoversFromReplayTranscript(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&namedTestTool{name: "get_tool_list", output: "Available tools (39): read_file, write_file"})

	repeatCall := func(id string) *llm.Response {
		return &llm.Response{
			Model:        "nemotron-3-30b",
			Provider:     "bundled-llama.cpp",
			FinishReason: llm.FinishReasonToolCalls,
			ToolCalls: []llm.ToolCall{{
				ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "get_tool_list", Arguments: `{}`},
			}},
		}
	}

	t.Run("pure transcript triggers recorded retry", func(t *testing.T) {
		llmc := &requestCapturingCompleter{
			responses: []*llm.Response{
				repeatCall("c1"),
				repeatCall("c2"),
				repeatCall("c3"),
				// First final-reply call copies the replay transcript format verbatim.
				{Content: "Assistant requested tool get_tool_list with arguments {}.\nTool result from get_tool_list: Available tools (39)"},
				// Retry with stricter instruction produces a readable plain-language answer.
				{Content: "I checked the available tools, and I need the parser file path before I can refactor it."},
			},
		}
		cfg := DefaultLoopConfig()
		loop := NewLoop(cfg, LoopDeps{
			LLM: llmc, Tools: reg, Context: NewContextBuilder(DefaultContextConfig()),
		})
		s := NewSession("sess-kop-499-retry", "agent-1", "TestBot")
		s.AddUserMessage("Refactor the configuration parser to support hot-reload.")
		obs := &recordingObserver{}
		ctx := llm.WithInferenceObserver(context.Background(), obs)

		got, err := loop.Run(ctx, s)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(got, "parser file path") {
			t.Fatalf("expected readable recovered answer, got %q", got)
		}
		var ev *observerEvent
		for i := range obs.events {
			if obs.events[i].eventType == "final_reply_requested" {
				ev = &obs.events[i]
			}
		}
		if ev == nil {
			t.Fatal("expected final_reply_requested event")
		}
		if ev.details["recovery"] != "retried_replay_transcript" {
			t.Errorf("recovery = %v, want retried_replay_transcript", ev.details["recovery"])
		}
	})

	t.Run("mixed prose and transcript strips transcript lines", func(t *testing.T) {
		llmc := &requestCapturingCompleter{
			responses: []*llm.Response{
				repeatCall("c1"),
				repeatCall("c2"),
				repeatCall("c3"),
				{Content: "Assistant requested tool get_tool_list with arguments {}.\nTool result from get_tool_list: Available tools (39)\nTo refactor the config parser, point me to the target file."},
			},
		}
		loop := NewLoop(DefaultLoopConfig(), LoopDeps{
			LLM: llmc, Tools: reg, Context: NewContextBuilder(DefaultContextConfig()),
		})
		s := NewSession("sess-kop-499-strip", "agent-1", "TestBot")
		s.AddUserMessage("Refactor the configuration parser to support hot-reload.")
		obs := &recordingObserver{}
		ctx := llm.WithInferenceObserver(context.Background(), obs)

		got, err := loop.Run(ctx, s)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "To refactor the config parser, point me to the target file.\n\nFiles changed: none" {
			t.Fatalf("stripped answer = %q, want plain prose with engine file-change status line", got)
		}
		var ev *observerEvent
		for i := range obs.events {
			if obs.events[i].eventType == "final_reply_requested" {
				ev = &obs.events[i]
			}
		}
		if ev == nil || ev.details["recovery"] != "stripped_replay_transcript" {
			t.Errorf("expected recovery=stripped_replay_transcript, got %+v", ev)
		}
	})
}
