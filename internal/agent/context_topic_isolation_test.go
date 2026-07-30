// context_topic_isolation_test.go pins the fix for the monolith-session
// history-bleed defect (Symptom A): a stale, topically-unrelated line from
// earlier in a long/dormant session resurfacing RAW in an unrelated later turn.
//
// Root cause: topic isolation (PartitionByTopic) keys the "current topic" off
// the latest USER message's TopicTag, but in production user messages are ALWAYS
// added with an empty tag (session.AddUserMessage -> AddUserMessageWithTopic("")).
// Only ASSISTANT messages carry a classified topic tag. So currentTopic was
// always "", PartitionByTopic short-circuited (everything treated as current
// topic), and the off-topic summarization mechanism never ran — every turn
// raw-replayed the full recent window, bleeding stale content in a monolith
// session.
//
// The fix derives currentTopic from the latest message carrying ANY topic tag
// (i.e. the latest assistant topic), re-enabling off-topic isolation.
package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestBuildRequest_StaleOffTopicSummarizedNotRawReplayed reproduces the bleed.
// Production message shape: user messages untagged, assistant messages carry the
// classified topic tag. A stale "leaseback/Northgate" block sits earlier in the
// replay window; recent activity is a different topic; the new user turn is
// untagged. The stale line must be ISOLATED (off-topic summary), never raw
// conversation history (ContextKindHistory) — raw replay is the bleed.
func TestBuildRequest_StaleOffTopicSummarizedNotRawReplayed(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000 // generous: budget is not the variable under test
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("You are a helpful assistant.")

	sess := NewSession("s1", "agent-id", "Test")

	const staleMarker = "Northgate under a leaseback arrangement"
	messages := []llm.Message{
		// Stale, topically-unrelated block (user untagged as in prod; assistant
		// carries the topic tag).
		{Role: "user", Content: "The depot is transferring to " + staleMarker + "."},
		{Role: "assistant", Content: "Noted the leaseback and transfer details.", TopicTag: "leaseback"},
		// Recent on-topic activity (a different topic).
		{Role: "user", Content: "How do I make quicksort stable?"},
		{Role: "assistant", Content: "Use a stable partition or an index tiebreak.", TopicTag: "algorithms"},
		// New untagged user turn (the unrelated current turn).
		{Role: "user", Content: "And what is the time complexity of mergesort?"},
	}

	req := cb.buildRequestFromMessages(sess, messages, nil)

	for _, m := range req.Messages {
		if m.ContextKind == llm.ContextKindHistory && strings.Contains(m.Content, staleMarker) {
			t.Fatalf("stale off-topic line raw-replayed as conversation history (topic isolation dead): role=%q content=%q", m.Role, m.Content)
		}
	}
}
