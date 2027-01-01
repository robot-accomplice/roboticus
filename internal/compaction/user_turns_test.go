package compaction

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

// A user turn is never chaff. It carries what the user asked for, the names they gave things and
// the constraints they set, and none of that is a digit, an ID or a path, so the proof cannot see
// it. The deterministic chaff pass cut "Narrow it again to what happens after a user interrupts a
// topic with a tool request." to "Narrow it again to", and "For this thread, call that narrowed
// concern continuity-under-interruption." to "For this thread, call", with the proof reporting
// every fact preserved. Twenty-four turns later the 3B was asked what the discussion had been
// narrowed to and could not say: the digest had deleted it (suite at 3d6a7307, 2026-10-02,
// long_mixed_topic_continuity). The sibling compressor already holds the same rule
// (agent.CompressContextMessages: "User messages are returned unchanged").
func TestCompact_KeepsUserTurnsVerbatim(t *testing.T) {
	window := []llm.Message{
		{Role: "user", Content: "Narrow it again to what happens after a user interrupts a topic with a tool request."},
		{Role: "assistant", Content: "After a user interrupts a conversation by requesting a tool, the system typically needs to handle this interruption without disrupting ongoing tasks, keeping the original topic available for a later return."},
		{Role: "user", Content: "For this thread, call that narrowed concern continuity-under-interruption. Reply with one sentence."},
	}
	digest, err := NewEngine(nil).Compact(context.Background(), window, 0)
	if err != nil {
		t.Fatal(err)
	}
	var users []string
	for _, m := range digest.Messages {
		if m.Role == "user" {
			users = append(users, m.Content)
		}
	}
	if len(users) != 2 || users[0] != window[0].Content || users[1] != window[2].Content {
		t.Fatalf("user turns must reach the digest verbatim, got %q", users)
	}
}
