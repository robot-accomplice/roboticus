package turntext

import (
	"roboticus/internal/pipeline/classify"
	"regexp"
	"strings"
)

var inlineURLStripPattern = regexp.MustCompile(`https?://\S+`)

// LooksLikeInspectionBackedArtifactAuthoring reports whether the turn both
// semantically leans artifact-write (via the bundled TurnClassifier head) and
// inspects local workspace/project paths to produce a report/summary (#356).
// Zero write-verb or refusal word lists are used here.
func LooksLikeInspectionBackedArtifactAuthoring(content string, cl classify.TurnClassification) bool {
	if !cl.LeansArtifactWrite() || !cl.LeansInspection() {
		return false
	}
	return strings.TrimSpace(content) != ""
}

func LooksLikeSourceBackedCodeTask(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	actionMarkers := []string{
		"refactor", "fix", "debug", "modify", "update", "extend",
		"rewrite", "migrate", "optimize", "support hot-reload",
		"add support", "rollback on failure", "emit structured change events",
	}
	targetMarkers := []string{
		"parser", "implementation", "codebase", "repository", "repo",
		"module", "function", "service", "handler", "pipeline",
		"config", "configuration", "current repository", "current codebase",
	}
	return ContainsAnyMarker(lower, actionMarkers) && ContainsAnyMarker(lower, targetMarkers)
}
