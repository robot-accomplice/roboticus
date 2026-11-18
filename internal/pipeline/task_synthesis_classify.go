// Code organization: part of package pipeline, split from task_synthesis.go (~500-line cap).
package pipeline

import (
	"regexp"
	"strings"
	"unicode"
)

// classifyIntent determines the user's intent from message content.
// Matches Rust's semantic classifier categories. Lexical signals (social
// detection, artifact contracts, marker lists) decide first; the embedding
// classification only rescues the two weak fallthrough defaults at the bottom
// (<50-char conversational and trailing general), upgrading them to task or
// question when the semantic intent is decisive. It never downgrades or
// overrides a lexical decision.
func classifyIntent(content string, cl TurnClassification) string {
	lower := strings.ToLower(content)
	artifactContract := ParseArtifactPromptContract(content)

	if looksLikePublicWebReadTurn(content) {
		return "question"
	}

	// Short phatic / social turns are not information-seeking even when they
	// contain question words like "what's" or "how's".
	if isSocialConversationalTurn(lower) {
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

	if looksLikeMemoryBackedActionTask(lower) {
		return "task"
	}

	// Question patterns.
	questionMarkers := []string{"what", "how", "why", "when", "where", "who", "which", "can you explain", "tell me"}
	for _, m := range questionMarkers {
		if strings.HasPrefix(lower, m) || strings.Contains(lower, "?") {
			return "question"
		}
	}

	// Code/technical patterns.
	codeMarkers := []string{
		"write code", "implement", "function", "class", "api",
		"debug", "fix bug", "refactor", "unit test", "test suite",
		"write tests", "failing test", "run the tests",
	}
	for _, m := range codeMarkers {
		if containsIntentMarker(lower, m) {
			return "code"
		}
	}

	// Task/action patterns.
	taskMarkers := []string{
		"create", "build", "make", "set up", "configure", "install", "deploy",
		"update", "delete", "remove", "send", "schedule", "count", "list",
		"find", "scan", "look in", "look at", "check", "inspect", "verify", "audit",
		"capture", "capturing",
		// Execution/run verbs. Without these, a short imperative like "rerun the
		// daily briefing now" matched no action marker and fell through to the
		// <50-char conversational default — routing an explicit action request to
		// social Conversation Mode with no tools. (Question-form "when does it
		// run?" is already classified as a question above, so these do not hijack
		// questions.)
		"run", "rerun", "re run", "restart", "execute", "trigger", "start",
		"launch", "invoke", "kick off",
	}
	for _, m := range taskMarkers {
		if containsIntentMarker(lower, m) {
			return "task"
		}
	}

	// Creative patterns.
	creativeMarkers := []string{"write", "compose", "draft", "generate", "brainstorm", "design", "story", "poem"}
	for _, m := range creativeMarkers {
		if containsIntentMarker(lower, m) {
			return "creative"
		}
	}

	// Weak fallthrough defaults. Semantic rescue: a marker-less imperative
	// ("get the nightly report job going again") or question must not land in
	// social Conversation Mode (zero tools) just because it is short and missed
	// every marker list — the live-verified misroute class.
	if cl.LeansAction() {
		return "task"
	}
	if cl.LeansQuestion() {
		return "question"
	}
	// A direct diagnostic/status question ("is anything broken?", "are you working?")
	// is information-seeking even when it's short and the semantic question margin
	// narrowly misses. It must NOT fall to the <50-char conversational default, which
	// would route it light (no introspection tools) AND trigger the status-suppression —
	// the #9 root: the framework answering "is anything broken?" with a false
	// "everything's fine". Classify it as a question. (Pairs with the PrepareForInference
	// suppression guard, which uses the same predicate.)
	if promptAsksOperationalStatus(lower) {
		return "question"
	}

	// Conversational.
	if len(content) < 50 {
		return "conversational"
	}

	return "general"
}

func isSocialConversationalTurn(lower string) bool {
	lower = strings.TrimSpace(lower)
	if lower == "" {
		return false
	}

	normalized := normalizeIntentLexicon(lower)
	padded := " " + normalized + " "
	socialMarkers := []string{
		"hello", "hi", "hey", "thanks", "thank you",
		"good morning", "good afternoon", "good evening",
		"how are you", "how's it going", "hows it going",
		"what's new", "whats new", "what is new",
		"anything new", "anything new with you",
		"what's up", "whats up", "what is up",
		"what's going on", "whats going on",
		"what's shakin", "whats shakin",
		"what's shaking", "whats shaking",
		"what's the good word", "whats the good word",
	}
	for _, marker := range socialMarkers {
		if strings.Contains(padded, " "+normalizeIntentLexicon(marker)+" ") {
			return true
		}
	}

	// Very short, clearly phatic turns should stay conversational even when
	// phrased informally as a question.
	words := len(strings.Fields(lower))
	return words <= 6 && (strings.HasPrefix(lower, "yo") || strings.HasPrefix(lower, "sup"))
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
