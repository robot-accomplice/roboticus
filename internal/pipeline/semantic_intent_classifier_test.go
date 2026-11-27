package pipeline

import (
	"context"
	"testing"
)

// Deterministic coverage: the lexical pre-filters and the nil-embedder fallback.
// Semantic separation (the centroid behavior) is validated by
// TestSemanticIntentCalibrationSoak against the pinned embedder.
func TestSemanticIntentClassifier_LexicalPrefiltersAndFallback(t *testing.T) {
	// Nil embedder: only the structural pre-filters answer; everything else abstains.
	c := NewSemanticIntentClassifier(nil)
	ctx := context.Background()

	if got, conf := c.Classify(ctx, "/status"); got != IntentCommand || conf == 0 {
		t.Errorf("slash command: got (%q, %.2f), want IntentCommand", got, conf)
	}
	if got, conf := c.Classify(ctx, "thanks"); got != IntentAcknowledgement || conf == 0 {
		t.Errorf("acknowledgement: got (%q, %.2f), want IntentAcknowledgement", got, conf)
	}
	// A fuzzy prompt with no embedder must abstain (conf 0): chat, no intent signal.
	if got, conf := c.Classify(ctx, "what model are you running on?"); conf != 0 || got != IntentChat {
		t.Errorf("nil embedder must abstain on fuzzy prompts: got (%q, %.2f), want (chat, 0)", got, conf)
	}
	if got, conf := c.Classify(ctx, ""); got != IntentChat || conf != 0 {
		t.Errorf("empty prompt: got (%q, %.2f), want (chat, 0)", got, conf)
	}
}
