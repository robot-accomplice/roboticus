package pipeline

import "testing"

func TestSemanticCacheBypassesContextDependentTurns(t *testing.T) {
	// The turn-collapse class: a content-keyed cache must never serve/store these.
	bypass := []string{
		"yes please do", "Yes, please do", "please do", "go ahead", "do it",
		"sounds good", "ok do it", "continue", "the second one", "yep", "sure",
	}
	for _, in := range bypass {
		if !shouldBypassSemanticCacheForPrompt(in) {
			t.Errorf("context-dependent input must bypass the response cache: %q", in)
		}
	}
	// Self-contained factual queries may still be cached.
	cacheable := []string{
		"Explain the difference between TCP and UDP in detail",
		"Write a haiku about the ocean and explain the imagery",
	}
	for _, in := range cacheable {
		if shouldBypassSemanticCacheForPrompt(in) {
			t.Errorf("self-contained query should remain cacheable: %q", in)
		}
	}
}
