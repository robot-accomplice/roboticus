package turntext

import (
	"regexp"
	"strings"
	"unicode"
)

func normalizeIntentLexicon(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
			continue
		}
		if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func containsIntentMarker(lower, marker string) bool {
	if strings.TrimSpace(lower) == "" || strings.TrimSpace(marker) == "" {
		return false
	}
	padded := " " + normalizeIntentLexicon(lower) + " "
	needle := " " + normalizeIntentLexicon(marker) + " "
	return strings.Contains(padded, needle)
}

func LooksLikeBoundedAuthoringTask(lower string) bool {
	if !LooksLikeFilesystemAuthoringTurn(lower) {
		return false
	}
	artifactCount := BoundedAuthoringArtifactCount(lower)
	if artifactCount == 0 || artifactCount > 3 {
		return false
	}

	complexityEscalators := []string{
		"analyze", "analysis", "investigate", "report", "summarize", "summary",
		"root cause", "compare", "evaluate", "plan", "strategy", "workflow",
		"system", "architecture", "pipeline", "debug", "fix bug", "implement",
	}
	return !ContainsAnyMarker(lower, complexityEscalators)
}

var authoringFilePattern = regexp.MustCompile(`\b(?:[a-z0-9_][a-z0-9_.-]*/)*[a-z0-9_][a-z0-9_.-]*\.(md|markdown|txt|json|yaml|yml|toml)\b`)

func BoundedAuthoringArtifactCount(lower string) int {
	matches := authoringFilePattern.FindAllString(lower, -1)
	if len(matches) > 0 {
		seen := make(map[string]struct{}, len(matches))
		for _, match := range matches {
			seen[match] = struct{}{}
		}
		return len(seen)
	}

	quantifiedArtifacts := []struct {
		markers []string
		count   int
	}{
		{[]string{"two notes", "two files", "two documents", "2 notes", "2 files", "2 documents"}, 2},
		{[]string{"three notes", "three files", "three documents", "3 notes", "3 files", "3 documents"}, 3},
	}
	for _, qa := range quantifiedArtifacts {
		if ContainsAnyMarker(lower, qa.markers) {
			return qa.count
		}
	}

	if ContainsAnyMarker(lower, []string{"note", "notes", "file", "files", "document", "documents", "doc", "docs"}) {
		return 1
	}
	return 0
}

func ContainsAnyMarker(lower string, markers []string) bool {
	for _, marker := range markers {
		if containsIntentMarker(lower, marker) {
			return true
		}
	}
	return false
}
