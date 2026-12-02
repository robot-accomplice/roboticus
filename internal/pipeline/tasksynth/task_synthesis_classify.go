// Code organization: part of package pipeline, split from task_synthesis.go (~500-line cap).
package tasksynth

import (
	"kopos/internal/pipeline/artifacts"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/turntext"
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
	artifactContract := artifacts.ParseArtifactPromptContract(content)

	if turntext.LooksLikePublicWebReadTurn(content, cl.LeansLiveWeb()) {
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

	if artifacts.LooksLikeArtifactWriteRetryTurn(content) {
		return "task"
	}

	if turntext.LooksLikeFocusedInspectionTurn(content, cl.LeansInspection()) {
		return "task"
	}

	if turntext.LooksLikeInspectionBackedArtifactAuthoring(content, cl) {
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

// classifyComplexity estimates task complexity from content and session context.
// Matches Rust's classify_complexity with feature extraction.
func classifyComplexity(content string, sessionTurns int) string {
	words := len(strings.Fields(content))
	lower := strings.ToLower(content)
	expectedArtifacts := artifacts.ParseExpectedArtifactSpecs(content)
	if turntext.LooksLikeSourceBackedCodeTask(content) {
		if words > 40 || len(turntext.ExtractSubtasks(content)) >= 2 {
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
	if artifacts.LooksLikeArtifactWriteRetryTurn(content) {
		return "simple"
	}
	artifactCount := turntext.BoundedAuthoringArtifactCount(lower)

	// Direct artifact authoring/editing requests should not get upcast on word
	// count or embedded artifact-body structure alone. Multiple explicit
	// artifacts can still be bounded direct work.
	if turntext.LooksLikeBoundedAuthoringTask(lower) {
		if artifactCount > 1 {
			return "moderate"
		}
		return "simple"
	}

	subtasks := turntext.ExtractSubtasks(content)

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
