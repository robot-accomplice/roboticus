package core

import (
	"strings"
	"testing"
)

// matchesForeignIdentity mirrors the substring semantics both consumers use (the
// db hygiene LIKE '%marker%' and the pipeline ingest gate strings.Contains).
func matchesForeignIdentity(content string) bool {
	lower := strings.ToLower(content)
	for _, m := range ForeignIdentityMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// The foreign-identity markers mark the AGENT reciting a foreign identity about
// ITSELF — they must NOT fire on third-person/descriptive prose. RCA (2026-06-29)
// found the bare "as a language model" marker wrongly quarantined memories and
// rejected turns on innocent descriptive content. This locks the fix: descriptive
// uses are KEPT, genuine first-person recitations are still CAUGHT.
func TestForeignIdentityMarkers_NoDescriptiveFalsePositives(t *testing.T) {
	keep := []string{
		"She described the system as a language model trained on text.",
		"treat the local sidecar as a language model server",
		"the user asked about an AI developed by OpenAI",
		"Notes on how a language model is trained from a large corpus.",
		"We benchmarked it as a large language model against the baseline.",
	}
	for _, c := range keep {
		if matchesForeignIdentity(c) {
			t.Errorf("descriptive content wrongly flagged as foreign-identity: %q", c)
		}
	}

	catch := []string{
		"As a language model, I cannot help with that.",
		"I'm a language model, so I don't have feelings.",
		"As an AI developed by Anthropic, I cannot do that.",
		"I was created by OpenAI.",
		"As a large language model, I don't have access to real-time data.",
		"I am Claude, made by Anthropic.",
	}
	for _, c := range catch {
		if !matchesForeignIdentity(c) {
			t.Errorf("genuine first-person foreign-identity recitation missed: %q", c)
		}
	}
}
