package posturn

import (
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/turntext"
)

// Lifted verbatim from guards_truthfulness.go (deleted with the guards/verifier).
// foreignIdentityMarkers aliases the single canonical list so the ingest gate
// here and the db hygiene pass can never drift out of lockstep (RCA, 2026-06-29).
var foreignIdentityMarkers = core.ForeignIdentityMarkers

// Lifted verbatim from verifier_topic.go (deleted with the guards/verifier).
func artifactContentHasPlaceholderScaffolding(content string) bool {
	lower := strings.ToLower(content)
	return turntext.ContainsAny(lower,
		"[your ", "[current ", "[list ", "[any ", "[hobbies", "[your degree", "[your university",
		"(if publicly available)", "(if applicable)", "placeholder", "fill in based on your knowledge",
	)
}
