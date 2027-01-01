package pipeline

import (
	"context"
	"roboticus/internal/pipeline/turnpolicy"
	"strings"
	"testing"
)

// The turn's retrieved memory reaches the model once, through the session's memory context, which
// the context builder renders as the memory band in front of the turn. PrepareForInference also
// copied it into the history as a "[Memory Context]" system message, so the same 3.7k-char block
// shipped twice on every turn (loyd turn 9881d39b, 2026-11-25: both copies in calls 1 and 2, and
// the request overflowed a 16384-token window on call 3). The memory-before-user ordering the
// history copy once provided is held by the band (internal/agent context_message_order tests).
func TestPrepareForInference_DoesNotDuplicateMemoryIntoHistory(t *testing.T) {
	p := New(PipelineDeps{})
	s := NewSession("s", "a", "n")
	s.AddUserMessage("Before the final question, answer with only READY.")
	s.SetMemoryContext("facts the memory stage retrieved")
	p.PrepareForInference(context.Background(), s, 1, turnpolicy.TurnEnvelopePolicy{})

	for _, m := range s.Messages() {
		if strings.Contains(m.Content, "facts the memory stage retrieved") {
			t.Fatalf("retrieved memory was copied into the history as a %s message: %q — the memory band already carries it", m.Role, m.Content)
		}
	}
	if got := s.MemoryContext(); got != "facts the memory stage retrieved" {
		t.Fatalf("the session's memory context changed to %q; the band reads it from there", got)
	}
	msgs := s.Messages()
	if last := msgs[len(msgs)-1]; last.Role != "user" {
		t.Fatalf("the user's instruction must stay last; the last message is a %s: %q", last.Role, last.Content)
	}
}
