package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// The per-inference-varying dynamic grounding tail (local time, selected-tool count, proof
// obligations) is assembled AFTER the prior conversation history and immediately BEFORE the
// current user turn.
//
// After the prior history, for the KV cache: llama.cpp reuses the cache only up to the first
// changed token, so grounding before the history caps reuse at the static prefix and re-prefills
// the whole (growing) history on every ReAct inference, the dominant local-host latency
// (recorded-state RCA, 9ce3b5ec). Here [static prefix + prior history] caches and only the
// grounding and the current turn re-prefill.
//
// Before the current user turn, for the answer: on 2026-10-01 the bundled 3B answered
// "answer with only READY" correctly 16 of 16 times with the user's instruction last, and 1 of 16
// times with the grounding and memory blocks after it (exact recorded request, only the order
// varied; v1.7.0 RCA continuity_topic_anchor_ready). With the context after the instruction it
// echoed the question back or redid an earlier task.
func TestBuildRequest_DynamicGroundingBetweenPriorHistoryAndCurrentTurn(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	cb.SetDynamicGroundingTail("## Runtime Context\n### Current Time\n- Local time: 2026-07-07T22:00:00Z\n")

	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("first user turn")
	sess.AddAssistantMessage("first assistant reply", nil)
	sess.AddUserMessage("current user question")

	req := cb.BuildRequest(sess)

	groundingIdx, currentUserIdx, priorReplyIdx := -1, -1, -1
	for i, msg := range req.Messages {
		switch {
		case msg.ContextKind == llm.ContextKindDynamicGrounding:
			groundingIdx = i
		case msg.Role == "user" && msg.Content == "current user question":
			currentUserIdx = i
		case msg.Role == "assistant" && msg.Content == "first assistant reply":
			priorReplyIdx = i
		}
	}
	if groundingIdx < 0 || currentUserIdx < 0 || priorReplyIdx < 0 {
		t.Fatalf("missing message: grounding=%d current user=%d prior reply=%d", groundingIdx, currentUserIdx, priorReplyIdx)
	}
	if groundingIdx < priorReplyIdx {
		t.Errorf("dynamic grounding (idx %d) must come AFTER the prior history (prior reply idx %d) so the history reuses the KV cache", groundingIdx, priorReplyIdx)
	}
	if groundingIdx > currentUserIdx {
		t.Errorf("dynamic grounding (idx %d) must come BEFORE the current user turn (idx %d) so the user's instruction is the last thing the model reads", groundingIdx, currentUserIdx)
	}
	got := 0
	for _, msg := range req.Messages {
		if strings.Contains(msg.Content, "Local time:") {
			got++
		}
	}
	if got != 1 {
		t.Errorf("expected exactly one grounding message with the local time, got %d", got)
	}
}

// The trailing overlay is different: it RESTATES the turn's instruction and output contract, so it
// stays after the user turn. Moving it in front cost the 3B its literal output contracts (7/10 in
// the original order, 0/10 consolidated; v1.7.0 RCA web_chat_stream_liveness, section 8). Only
// context that is not an instruction moves in front of the user turn.
func TestBuildRequest_TrailingOverlayStaysAfterCurrentTurn(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	cb.SetDynamicGroundingTail("## Runtime Context\n- Local time: now\n")

	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("current user question")

	req := cb.BuildRequestWithTrailingSystemOverlay(sess, []string{"Reply with exactly: web stream lifecycle ok"})
	userIdx, overlayIdx := -1, -1
	for i, msg := range req.Messages {
		if msg.Role == "user" {
			userIdx = i
		}
		if strings.Contains(msg.Content, "web stream lifecycle ok") {
			overlayIdx = i
		}
	}
	if userIdx < 0 || overlayIdx < 0 || overlayIdx < userIdx {
		t.Fatalf("the trailing overlay (idx %d) must stay after the user turn (idx %d)", overlayIdx, userIdx)
	}
}

// The session-names note is context the 3B uses only AFTER the question: 0 of 28 right with it (or
// the full history) before the question, 3 of 4 with it after (pipeline sessionNamesNote).
func TestBuildRequest_SessionNamesNoteFollowsTheCurrentTurn(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("Return to the original topic.")
	sess.SetSessionNamesNote("[Named in this session] continuity-under-interruption")

	req := cb.BuildRequest(sess)
	userIdx, noteIdx := -1, -1
	for i, msg := range req.Messages {
		if msg.Role == "user" {
			userIdx = i
		}
		if strings.Contains(msg.Content, "[Named in this session]") {
			noteIdx = i
		}
	}
	if userIdx < 0 || noteIdx < userIdx {
		t.Fatalf("the names note (idx %d) must follow the current turn (idx %d)", noteIdx, userIdx)
	}
}

// The output-contract note is the LAST message, where the replay measured it: the recorded
// web_chat_stream_liveness request went from 3/10 to 10/10 with the note appended after everything
// else (pipeline outputContractNote). It must follow the names note and every other overlay entry.
func TestBuildRequest_OutputContractNoteIsLast(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("Reply in one short sentence that includes the phrase web stream lifecycle ok.")
	sess.SetSessionNamesNote("[Named in this session] continuity-under-interruption")
	sess.SetOutputContractNote("[Output contract for this reply]\n- Include this exact phrase, word for word: web stream lifecycle ok")

	req := cb.BuildRequestWithTrailingSystemOverlay(sess, []string{"[reflect brief]"})
	last := req.Messages[len(req.Messages)-1]
	if last.Role != "system" || !strings.Contains(last.Content, "[Output contract for this reply]") {
		t.Fatalf("the contract note must be the last message; last is %s: %.80q", last.Role, last.Content)
	}
}

// The findings note follows the current turn, after the names note: the position the replay
// measured (6/6 after the question, 0/6 in front of it; pipeline findingsNote).
func TestBuildRequest_FindingsNoteFollowsTheCurrentTurn(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("Return to the original topic.")
	sess.SetSessionNamesNote("[Named in this session] continuity-under-interruption")
	sess.SetSessionFindingsNote("[Observed earlier in this session, with tools]\n- glob_files(...) -> done: found 2: roadmap.json, v1.0.7-roadmap.md")

	req := cb.BuildRequest(sess)
	userIdx, namesIdx, findIdx := -1, -1, -1
	for i, msg := range req.Messages {
		switch {
		case msg.Role == "user":
			userIdx = i
		case strings.Contains(msg.Content, "[Named in this session]"):
			namesIdx = i
		case strings.Contains(msg.Content, "[Observed earlier in this session"):
			findIdx = i
		}
	}
	if userIdx < 0 || findIdx < userIdx || findIdx < namesIdx {
		t.Fatalf("findings note (idx %d) must follow the user turn (idx %d) and the names note (idx %d)", findIdx, userIdx, namesIdx)
	}
}
