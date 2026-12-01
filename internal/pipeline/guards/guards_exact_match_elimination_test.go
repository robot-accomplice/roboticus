package guards

import (
	"testing"
)

// TestNamedTopicContinuityGuardEliminated pins the operator directive (v1.3.4):
// eliminate the exact-match guards, DELETE not de-fang. NamedTopicContinuityGuard
// retried any return-to-topic answer that did not contain the literal
// session topic anchor (strings.Contains), so a semantically-correct answer that
// phrased the topic differently was flagged and retried to exhaustion — the brittle
// exact-match that flipped long_mixed_topic_continuity run-to-run. It no longer
// exists: not registered, not in any preset chain.
func TestNamedTopicContinuityGuardEliminated(t *testing.T) {
	r := NewDefaultGuardRegistry()
	if _, ok := r.Get("named_topic_continuity"); ok {
		t.Fatal("named_topic_continuity guard must be eliminated from the registry (delete, not de-fang)")
	}
	for _, preset := range []GuardSetPreset{GuardSetFull, GuardSetStream} {
		chain := r.Chain(preset)
		for _, g := range chain.guards {
			if g.Name() == "named_topic_continuity" {
				t.Fatalf("named_topic_continuity must not appear in preset %v", preset)
			}
		}
	}
}
