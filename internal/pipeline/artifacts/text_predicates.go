package artifacts

import (
	"kopos/internal/pipeline/turntext"
	"strings"
)

// Lifted verbatim from guards_behavioral_deferral_evidence.go (deleted with the guards/verifier).
func LooksLikeArtifactWriteTurn(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	return len(ParseExpectedArtifactSpecs(content)) > 0 ||
		LooksLikeArtifactWriteRetryTurn(content) ||
		turntext.LooksLikeBoundedAuthoringTask(lower) ||
		turntext.LooksLikeFilesystemAuthoringTurn(lower)
}
