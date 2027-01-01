package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// An assistant message carrying a tool_call whose RESULT is not in the request is a request the
// provider is entitled to reject, and does.
//
// RECORDED (release soak 2026-08-15, battery stage, evidence retained at
// ~/roboticus-tests/run-agent-behavior-soak-20260815-141328). Six release-gate findings, three
// distinct tools:
//
//	moonshot 400: "an assistant message with 'tool_calls' must be followed by tool messages
//	responding to each 'tool_call_id'. The following tool_call_ids did not have response
//	messages: request_tools:5"   (also write_file:20, recall_memory:1)
//
// The framework diagnosed itself correctly in the same log line -- "framework contract error
// (invalid request the framework built): provider is healthy; breaker NOT tripped, fix the request
// shape" -- and every failure was immediately preceded by
// "current-turn evidence exceeded the input budget; degraded the OLDEST steps".
//
// WHY IT REACHES HERE. chunkConversationMessages pairs an assistant tool_calls message with its
// results, but only CONTIGUOUS ones: it stops at the first non-tool message. A result that is not
// adjacent lands in its own chunk, and budget trimming then drops that chunk while keeping the
// assistant message that called it. Pairing at chunk time cannot be the only defence, because it is
// one of several ways the pair can come apart (a result never recorded is another), so the invariant
// is enforced on the assembled list: what we hand a provider is well-formed, whatever produced it.
//
// It presented as provider flakiness rather than as a defect: every scenario still PASSED, because
// the framework falls back to another provider and recovers. Only the log finding caught it.
func TestDropOrphanedToolCalls_RemovesACallWithNoResult(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "count the markdown files"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "request_tools:5", Type: "function"}}},
		// The result for request_tools:5 was dropped by budget trimming.
		{Role: "user", Content: "and now summarize"},
	}

	got := dropOrphanedToolCalls(msgs)

	for _, m := range got {
		for _, tc := range m.ToolCalls {
			t.Fatalf("an unanswered tool_call survived assembly (%s); the provider rejects the whole request", tc.ID)
		}
	}
	// The turn's prose must survive: dropping the CALL must not drop the conversation.
	if len(got) != 3 {
		t.Fatalf("got %d messages, want the two user turns and the assistant message kept: %+v", len(got), got)
	}
}

// A well-formed pair is untouched, including when the result is NOT adjacent to its call -- which is
// exactly the shape chunking mishandles, so the invariant must be judged on the whole list.
func TestDropOrphanedToolCalls_KeepsAnsweredCallsEvenWhenNotAdjacent(t *testing.T) {
	msgs := []llm.Message{
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "write_file:20", Type: "function"}}},
		{Role: "system", Content: "[an interleaved ambient note]"},
		{Role: "tool", ToolCallID: "write_file:20", Content: "wrote 1 file"},
	}

	got := dropOrphanedToolCalls(msgs)

	if len(got) != 3 {
		t.Fatalf("a well-formed call/result pair was altered: %+v", got)
	}
	if len(got[0].ToolCalls) != 1 {
		t.Fatalf("an ANSWERED tool_call was stripped; only unanswered ones may be: %+v", got[0])
	}
}

// A tool RESULT with no surviving call is equally invalid, and is the mirror of the recorded case:
// trimming can drop either side. It must not be shipped either.
func TestDropOrphanedToolCalls_RemovesAResultWithNoCall(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "hi"},
		{Role: "tool", ToolCallID: "recall_memory:1", Content: "some recalled text"},
	}

	got := dropOrphanedToolCalls(msgs)

	for _, m := range got {
		if m.Role == "tool" {
			t.Fatalf("a tool result with no matching call survived: %+v", m)
		}
	}
}

// An assistant message with SOME answered and some unanswered calls keeps only the answered ones,
// rather than being dropped whole: the answered work is real evidence and the turn still needs it.
func TestDropOrphanedToolCalls_KeepsTheAnsweredHalfOfAMixedMessage(t *testing.T) {
	msgs := []llm.Message{
		{Role: "assistant", Content: "working", ToolCalls: []llm.ToolCall{
			{ID: "kept:1", Type: "function"},
			{ID: "orphan:2", Type: "function"},
		}},
		{Role: "tool", ToolCallID: "kept:1", Content: "ok"},
	}

	got := dropOrphanedToolCalls(msgs)

	if len(got[0].ToolCalls) != 1 || got[0].ToolCalls[0].ID != "kept:1" {
		t.Fatalf("want only the answered call retained, got %+v", got[0].ToolCalls)
	}
}
