package pipeline

import (
	"context"
	"strings"
	"testing"
)

// The turn's retrieved memory goes in front of its user message. Appended after it, the memory
// block (with the grounding) stood between the user's instruction and the answer, and the bundled
// 3B answered "answer with only READY" 1 of 16 times instead of 16 of 16 (v1.7.0 RCA
// continuity_topic_anchor_ready).
func TestPrepareForInference_MemoryGoesBeforeTheUserTurn(t *testing.T) {
	p := New(PipelineDeps{})
	s := NewSession("s", "a", "n")
	s.AddUserMessage("Before the final question, answer with only READY.")
	p.PrepareForInference(context.Background(), s, "facts the memory stage retrieved", 1, TurnEnvelopePolicy{})

	msgs := s.Messages()
	last := msgs[len(msgs)-1]
	if last.Role != "user" {
		t.Fatalf("the user's instruction must stay last; the last message is a %s: %q", last.Role, last.Content)
	}
	prev := msgs[len(msgs)-2]
	if prev.Role != "system" || !strings.HasPrefix(prev.Content, "[Memory Context]") {
		t.Fatalf("the memory block must sit directly before the user turn, got %s %q", prev.Role, prev.Content)
	}
}
