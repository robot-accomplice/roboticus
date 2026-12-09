package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/llm"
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
	for name, resp := range map[string]*llm.Response{
		"empty":          {Content: ""},
		"machine output": {Content: "### Ran Playwright code\n[ref=e2]"},
	} {
		l, _ := finalReplyLoop(resp)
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

func requestCarries(req *llm.Request, text string) bool {
	for _, m := range req.Messages {
		if strings.Contains(m.Content, text) {
			return true
		}
	}
	return false
}
