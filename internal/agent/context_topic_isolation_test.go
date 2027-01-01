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
		// carries the topic tag). It is from an earlier sitting: the session was
		// dormant before the recent activity, which is the case this test is about.
		{Role: "user", Content: "The depot is transferring to " + staleMarker + ".", EarlierSitting: true},
		{Role: "assistant", Content: "Noted the leaseback and transfer details.", TopicTag: "leaseback", EarlierSitting: true},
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

// Within one sitting every earlier exchange stays verbatim, whatever its topic tag. Recorded on
// A live instance (session 6c62d0d8, 2026-12-07): word-overlap tagging gave each of 18 turns a new topic,
// so the itinerary the agent wrote three exchanges back reached the model only as a 120-character
// summary. Asked to find its errors, the model could not see what it had written. The topic
// classifiers we have misjudged 5 of those 18 turns, so a topic tag must not decide what recent
// history the model sees. Only a long pause (an earlier sitting) does.
func TestBuildRequest_SameSittingOffTopicStaysVerbatim(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("You are a helpful assistant.")
	sess := NewSession("s1", "agent-id", "Test")

	const itinerary = "Tuesday Dec 8: Vereda da Ponta de Sao Lourenco (PR8), about 2 hours, wind layer advised."
	messages := []llm.Message{
		{Role: "user", Content: "Please email Ashley a suggested itinerary until the 12th."},
		{Role: "assistant", Content: itinerary, TopicTag: "topic-10"},
		{Role: "user", Content: "Looks great! Send away"},
		{Role: "assistant", Content: "The email tools are blocked this turn.", TopicTag: "topic-11"},
		{Role: "user", Content: "Use amachen@pm.me instead"},
		{Role: "assistant", Content: "Sent it.", TopicTag: "topic-12"},
		{Role: "user", Content: "Great but there are some factual errors"},
		{Role: "assistant", Content: "What errors did you spot?", TopicTag: "topic-13"},
		{Role: "user", Content: "Review for yourself and see if you can identify them"},
	}

	req := cb.buildRequestFromMessages(sess, messages, nil)

	for _, m := range req.Messages {
		if m.ContextKind == llm.ContextKindHistory && m.Role == "assistant" && m.Content == itinerary {
			return
		}
	}
	t.Fatalf("the itinerary from this sitting must reach the model verbatim as history; it did not")
}
