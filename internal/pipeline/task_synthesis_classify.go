// Code organization: part of package pipeline, split from task_synthesis.go (~500-line cap).
package pipeline

import (
	"kopos/internal/pipeline/classify"
	"regexp"
	"strings"
	"unicode"
)

// classifyIntent determines the user's intent from the turn. Structural
// contracts decide first (a parsed artifact contract, a retry of an artifact
// write, an inspection target). The social, action and question heads of the
// turn classifier decide the rest (KOP-428 B3); no word list decides anything.
// When no head leans, the turn abstains and routes as "task": the model keeps
// its full tool surface and judges the turn itself.
func classifyIntent(content string, cl classify.TurnClassification) string {
	artifactContract := ParseArtifactPromptContract(content)

	if looksLikePublicWebReadTurn(content, cl.LeansLiveWeb()) {
		return "question"
	}

	// Short phatic / social turns are not information-seeking even when they
	// phrase themselves as a question ("what's up?").
	if cl.LeansSocial() {
		return "conversational"
	}

	// A bounded expected-artifact contract is authoritative. Source-backed exact
	// authoring should stay on the direct authoring path rather than being
	// reclassified as generic code work because of JSON/Markdown/workflow nouns.
	if len(artifactContract.ExpectedOutputs) > 0 {
		return "task"
	}

	if looksLikeArtifactWriteRetryTurn(content) {
		return "task"
	}

	if looksLikeFocusedInspectionTurn(content, cl.LeansInspection()) {
		return "task"
	}

	if looksLikeInspectionBackedArtifactAuthoring(content, cl) {
		return "task"
	}

	// Action is checked before question: its threshold is the question/action gap
	// midpoint, so it does not capture ambiguous questions. See
	// TurnIntentActionThreshold.
	if cl.LeansAction() {
		return "task"
	}
	if cl.LeansQuestion() {
		return "question"
	}
	return "task"
}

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

// classifyComplexity estimates task complexity from content and session context.
// Matches Rust's classify_complexity with feature extraction.
func classifyComplexity(content string, sessionTurns int) string {
	words := len(strings.Fields(content))
	lower := strings.ToLower(content)
	expectedArtifacts := ParseExpectedArtifactSpecs(content)
	if looksLikeSourceBackedCodeTask(content) {
		if words > 40 || len(extractSubtasks(content)) >= 2 {
			return "complex"
		}
		return "moderate"
	}
	if len(expectedArtifacts) > 0 {
		if len(expectedArtifacts) > 1 {
			return "moderate"
		}
		return "simple"
	}
	if looksLikeArtifactWriteRetryTurn(content) {
		return "simple"
	}
	artifactCount := boundedAuthoringArtifactCount(lower)

	// Direct artifact authoring/editing requests should not get upcast on word
	// count or embedded artifact-body structure alone. Multiple explicit
	// artifacts can still be bounded direct work.
	if looksLikeBoundedAuthoringTask(lower) {
		if artifactCount > 1 {
			return "moderate"
		}
		return "simple"
	}

	subtasks := extractSubtasks(content)

	// Multi-step tasks are inherently more complex.
	if len(subtasks) >= 3 {
		return "complex"
	}

	// Long, detailed requests.
	if words > 100 {
		return "complex"
	}

	// Medium-length requests with technical markers.
	techMarkers := []string{"integrate", "migrate", "architecture", "system", "pipeline", "workflow"}
	techCount := 0
	for _, m := range techMarkers {
		if strings.Contains(lower, m) {
			techCount++
		}
	}
	if techCount >= 2 || (words > 40 && techCount >= 1) {
		return "complex"
	}

	if words > 30 || len(subtasks) > 0 {
		return "moderate"
	}

	return "simple"
}

func looksLikeBoundedAuthoringTask(lower string) bool {
	actionMarkers := []string{
		"create", "write", "draft", "make", "add", "update", "edit",
		"capture", "capturing",
	}
	artifactMarkers := []string{
		"note", "document", "doc", "markdown", ".md", "file", "vault", "obsidian",
	}
	artifactCount := boundedAuthoringArtifactCount(lower)
	hasArtifactSignal := containsAnyMarker(lower, artifactMarkers) || artifactCount > 0
	if !containsAnyMarker(lower, actionMarkers) || !hasArtifactSignal {
		return false
	}
	if artifactCount == 0 || artifactCount > 3 {
		return false
	}

	complexityEscalators := []string{
		"analyze", "analysis", "investigate", "report", "summarize", "summary",
		"root cause", "compare", "evaluate", "plan", "strategy", "workflow",
		"system", "architecture", "pipeline", "debug", "fix bug", "implement",
	}
	return !containsAnyMarker(lower, complexityEscalators)
}

var authoringFilePattern = regexp.MustCompile(`\b(?:[a-z0-9_][a-z0-9_.-]*/)*[a-z0-9_][a-z0-9_.-]*\.(md|markdown|txt|json|yaml|yml|toml)\b`)

func boundedAuthoringArtifactCount(lower string) int {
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
		if containsAnyMarker(lower, qa.markers) {
			return qa.count
		}
	}

	if containsAnyMarker(lower, []string{"note", "notes", "file", "files", "document", "documents", "doc", "docs"}) {
		return 1
	}
	return 0
}

func containsAnyMarker(lower string, markers []string) bool {
	for _, marker := range markers {
		if containsIntentMarker(lower, marker) {
			return true
		}
	}
	return false
}

// capabilityTokens extracts capability-relevant tokens from user content.
// Matches Rust's capability_tokens: non-alphanumeric split, min 4 chars.
func capabilityTokens(content string) []string {
	words := lexiconTokens(content)
	seen := make(map[string]struct{}, len(words))
	var tokens []string
	for _, w := range words {
		if _, dup := seen[w]; dup {
			continue
		}
		seen[w] = struct{}{}
		tokens = append(tokens, w)
	}
	return tokens
}

func lexiconTokens(content string) []string {
	words := strings.FieldsFunc(strings.ToLower(content), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	var tokens []string
	for _, w := range words {
		if len(w) < 4 {
			continue
		}
		tokens = append(tokens, w)
	}
	return tokens
}
