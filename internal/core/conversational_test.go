package core

import "testing"

func TestIsContextDependentPrompt(t *testing.T) {
	// Affirmations, continuations, short references — answer depends on the
	// pending action, not the words. These must never be content-cached.
	dependent := []string{
		"yes", "yep", "sure", "ok", "okay", "no", "nope",
		"yes please do", "Yes, please do", "please do", "go ahead", "do it",
		"sounds good", "ok do it", "continue", "the second one", "both",
		"do that", "the other", "  Continue  ", "go for it",
	}
	for _, in := range dependent {
		if !IsContextDependentPrompt(in) {
			t.Errorf("context-dependent input must be detected: %q", in)
		}
	}

	// Self-contained queries (>3 words, not an affirmation) stay cacheable.
	selfContained := []string{
		"Explain the difference between TCP and UDP in detail",
		"Write a haiku about the ocean and explain the imagery",
		"Describe how a relational query planner chooses indexes",
	}
	for _, in := range selfContained {
		if IsContextDependentPrompt(in) {
			t.Errorf("self-contained query must remain cacheable: %q", in)
		}
	}

	if IsContextDependentPrompt("") {
		t.Error("empty input is not context-dependent")
	}
}
