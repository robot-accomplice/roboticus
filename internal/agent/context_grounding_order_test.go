package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// The per-inference-varying dynamic grounding tail (local time, selected-tool count, proof
// obligations) MUST be assembled AFTER the conversation history, not in the leading system
// preamble. llama.cpp reuses the KV cache only up to the first changed token, so grounding
// before the history caps reuse at the static prefix and re-prefills the whole (growing)
// history on every ReAct inference — the dominant local-host latency (recorded-state RCA:
// cache_n reuse stopped exactly at the static prefix). With grounding last, [static prefix +
// history] caches and only the trailing grounding + current turn re-prefill. This test pins
// that ordering so a future reorder can't silently reintroduce the whole-history re-prefill.
func TestBuildRequest_DynamicGroundingAfterHistory(t *testing.T) {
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

	groundingIdx, lastHistoryIdx := -1, -1
	for i, msg := range req.Messages {
		if msg.ContextKind == llm.ContextKindDynamicGrounding {
			groundingIdx = i
		}
		if msg.Role == "user" || msg.Role == "assistant" {
			lastHistoryIdx = i
		}
	}
	if groundingIdx < 0 {
		t.Fatal("dynamic grounding message not present in request")
	}
	if lastHistoryIdx < 0 {
		t.Fatal("no conversation history in request")
	}
	if groundingIdx < lastHistoryIdx {
		t.Errorf("dynamic grounding (idx %d) must come AFTER the conversation history (last history idx %d) so the history reuses the KV cache; got grounding before history", groundingIdx, lastHistoryIdx)
	}
	// Sanity: the grounding content is still present exactly once.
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
