package classify

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

// The gate must be INERT on the n-gram floor — whether the embedder is the
// configured fallback or a configured provider that silently fell back to
// n-gram at runtime (e.g. ollama down mid-session). n-gram cannot separate
// topics, so acting on it spuriously displaces genuine continuations
// ("what about tomorrow" misfired before this guard). Inert means: never
// displace, so the worst case is the prior resume behavior, never a dropped
// continuation.
func TestPendingActionTopicDiverges_InertOnNgramFloor(t *testing.T) {
	ctx := context.Background()
	ec := llm.NewEmbeddingClient(nil) // n-gram floor
	c := NewGuardSemanticClassifier(ec)
	const subject = "navigate to MeteoSwiss for the Springfield weather forecast"
	for _, msg := range []string{
		"what about tomorrow",
		"let's do the flight stuff",
		"switch to planning my dubai trip",
		"please do",
	} {
		if c.PendingActionTopicDiverges(ctx, msg, subject) {
			t.Errorf("n-gram floor must never displace (msg=%q); n-gram cannot judge topic divergence", msg)
		}
	}
}

func TestPendingActionTopicDiverges_ConservativeGuards(t *testing.T) {
	ctx := context.Background()

	// A nil classifier never displaces.
	var nilClassifier *GuardSemanticClassifier
	if nilClassifier.PendingActionTopicDiverges(ctx, "anything", "subject") {
		t.Error("nil classifier must not report divergence")
	}

	// A classifier with no embedding client never displaces (no semantic signal).
	noEC := NewGuardSemanticClassifier(nil)
	if noEC.PendingActionTopicDiverges(ctx, "let's do the flight stuff", "navigate MeteoSwiss for Springfield weather") {
		t.Error("classifier without an embedder must fail safe to non-divergence")
	}

	// Empty inputs never displace (cannot judge divergence).
	if noEC.PendingActionTopicDiverges(ctx, "", "subject") {
		t.Error("empty message must not report divergence")
	}
	if noEC.PendingActionTopicDiverges(ctx, "message", "") {
		t.Error("empty pending subject must not report divergence")
	}
}
