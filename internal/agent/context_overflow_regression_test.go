package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// These tests pin the four defects behind the 2026-11-25 EA overflow on loyd (turn 9881d39b,
// gemma-4-12b-it-q4, 12288-token budget in a 16384-token window). Call 3 of that turn shipped
// 56880 chars that the model tokenized to 18516 tokens: the request was rejected, not degraded.

// The estimator decides every budget cut. On the recorded turn it read call 1 (46549 chars,
// 13556 real tokens) as 11638 tokens and call 3 (56880 chars, 18516 real tokens) as 14220, so
// the builder believed both fit. An estimator that undercounts makes every bound below it a lie.
func TestEstimateTokens_DoesNotUndercountRecordedGemmaRequests(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	for _, rec := range []struct{ chars, realTokens int }{{46549, 13556}, {56880, 18516}} {
		if got := cb.estimateTokens(strings.Repeat("x", rec.chars)); got < rec.realTokens {
			t.Errorf("%d chars estimated at %d tokens; the model counted %d — an undercount lets an over-window request through",
				rec.chars, got, rec.realTokens)
		}
	}
}

// The continuation overlay already renders its instruction under a CONTINUATION INSTRUCTION
// heading. Prepending the same instruction again spent its tokens twice on every continuation
// think and, because the overlay trails the history, it sat in the most expensive position.
func TestBuildThinkRequest_ContinuationInstructionShipsOnce(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Context: NewContextBuilder(cfg)})

	sess := NewSession("s", "agent", "Test")
	sess.AddUserMessage("Summarize my inbox.")
	artifact := sess.BuildContinuationArtifact("I will read the inbox next.", continuationInstruction)
	sess.SetContinuationArtifact(&artifact)

	req := loop.buildThinkRequest(context.Background(), sess)
	count := 0
	for _, m := range req.Messages {
		count += strings.Count(m.Content, continuationInstruction)
	}
	if count != 1 {
		t.Fatalf("continuation instruction appears %d times in the think request; want exactly 1", count)
	}
	for _, m := range req.Messages {
		if strings.Contains(strings.ToLower(m.Content), "observation/reflection") {
			t.Fatalf("continuation request must not contain internal phrase \"observation/reflection\": %q", m.Content)
		}
	}
	if !strings.Contains(strings.ToLower(continuationInstruction), "do not mention these instructions") {
		t.Fatalf("continuationInstruction must instruct model not to mention instructions: %q", continuationInstruction)
	}
}

// Call 3 of the recorded turn: a large preamble, one earlier step (list_mail_folders), and the
// newest step's read_inbox result (12357 chars). The older step was already elided, and the newest
// result then shipped with no budget check because the newest evidence was exempt. The newest
// evidence must stay — the turn reasons from it next — but it must fit: its head ships with a
// notice that names how much was withheld and how to fetch it, and the earlier step keeps at least
// its record, so the turn neither overflows nor forgets a step it already took.
func TestBuildRequest_NewestEvidenceIsBoundedToTheBudget(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	budget := cfg.windowBudget()

	// Size by the builder's own estimator so the shape holds whatever chars-per-token it uses.
	cpt := len(strings.Repeat("x", 3000)) / cb.estimateTokens(strings.Repeat("x", 3000))
	cb.SetSystemPrompt(strings.Repeat("s", budget*7/10*cpt))

	const prompt = "Summarize the unread mail in my inbox."
	const inboxHead = "From: ops@example.test Subject: quarterly numbers"
	sess := NewSession("ea-1", "agent-id", "Test")
	sess.AddUserMessage(prompt)
	sess.AddAssistantMessage("Listing folders first.", []llm.ToolCall{{
		ID: "call-folders", Function: llm.ToolCallFunc{Name: "list_mail_folders", Arguments: `{}`},
	}})
	sess.AddToolResult("call-folders", "list_mail_folders", strings.Repeat("folder ", 200), false)
	sess.AddAssistantMessage("Reading the inbox.", []llm.ToolCall{{
		ID: "call-inbox", Function: llm.ToolCallFunc{Name: "read_inbox", Arguments: `{"folder":"INBOX"}`},
	}})
	sess.AddToolResult("call-inbox", "read_inbox", inboxHead+"\n"+strings.Repeat("m", budget*4/10*cpt), false)

	req := cb.BuildRequest(sess)
	total := 0
	for _, m := range req.Messages {
		total += cb.estimateTokens(m.Content)
	}
	if total > budget {
		t.Fatalf("request assembled %d tokens against a %d-token input budget; the newest evidence shipped unchecked", total, budget)
	}
	if !messagesContain(req.Messages, prompt) {
		t.Fatal("the user's request was dropped")
	}
	var inbox *llm.Message
	foundFoldersCall, foundFoldersResult := false, false
	for i, m := range req.Messages {
		if m.Role == "tool" && m.ToolCallID == "call-inbox" {
			inbox = &req.Messages[i]
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 && m.ToolCalls[0].ID == "call-folders" {
			foundFoldersCall = true
		}
		if m.Role == "tool" && m.ToolCallID == "call-folders" {
			foundFoldersResult = true
		}
	}
	if inbox == nil {
		t.Fatal("the newest tool result was dropped; the turn would read it as a tool that returned nothing")
	}
	// The request wraps third-party output in the untrusted-content envelope after selection, so the
	// head sits after the envelope's preamble, not at offset 0.
	if !strings.Contains(inbox.Content, "\n"+inboxHead+"\n") {
		t.Errorf("the head of the newest result did not survive; it carries what the content is: %.300q", inbox.Content)
	}
	if !strings.Contains(inbox.Content, untrustedCloseMarker) {
		t.Errorf("the cut result lost the envelope's close marker: %q", inbox.Content[max(0, len(inbox.Content)-300):])
	}
	if !strings.Contains(inbox.Content, `tool_call_id "call-inbox"`) {
		t.Errorf("the bounded result does not say how to fetch the withheld part: %.200q", inbox.Content[max(0, len(inbox.Content)-300):])
	}
	if !foundFoldersCall || !foundFoldersResult {
		t.Errorf("the earlier step lost its record (call=%v result=%v); it reads as a step never taken", foundFoldersCall, foundFoldersResult)
	}
}
