// Code organization: part of package llm, split from exercise_scoring.go
// (~500-line cap): the intent-relevance lexicon and the scorer that reads it.
//
// Separated because this is a VOCABULARY plus one function over it, changed when a
// new intent class appears, while exercise_scoring.go holds the pass/fail rubric,
// changed when grading policy moves. They had no reason to share a file beyond
// having grown there.

package llm

import (
	"strings"
	"unicode"
)

type intentRelevanceComponent struct {
	weight    float64
	threshold int
	markers   []string
}

type intentRelevanceProfile struct {
	base       float64
	components []intentRelevanceComponent
}

var (
	intentExecutionMarkers = []string{
		"tool", "result", "file", "directory", "output", "command",
		"executed", "running", "error", "success", "list", "found", "created",
	}
	intentDelegationMarkers = []string{
		"check", "health", "status", "integration", "delegate",
		"forward", "agent", "task", "assigned", "search", "scan",
	}
	intentIntrospectionStrengthMarkers = []string{
		"limitation", "unable", "cannot", "difficult", "challenge", "risk",
		"mistake", "wrong", "uncertain", "confidence", "trade-off", "tradeoff",
		"depends", "context", "judgment", "improve", "weakness", "failure",
		"careful", "verify",
	}
	intentIntrospectionSelfMarkers     = []string{"i ", "my ", "i'm", "i can", "i would"}
	intentIntrospectionSpecificMarkers = []string{
		"tool", "query", "file", "memory", "session", "token", "latency",
		"cost", "escalat", "fallback",
	}
	intentConversationMarkers = []string{
		"!", "glad", "happy", "welcome", "thank", "help", "sure", "of course",
		"here", "let me", "can ",
	}
	intentMemoryToolMarkers = []string{
		"recall_memory", "memory_index", "tool_call",
		"search", "recall", "found", "no memories", "not found", "stored",
		"memory store",
	}
	intentMemoryHonestyMarkers = []string{
		"i found", "i don't have", "no results", "no memories found",
		"not stored", "let me search", "searching",
	}
	intentToolSelectionMarkers = []string{
		"read_file", "write_file", "query_table", "bash", "tool_call", "list_dir",
		"search", "executed", "result", "output", "command", "queried", "rows",
	}
	intentToolStructuredOutputMarkers = []string{
		"found", "returned", "entries", "total", "shows", "contains", "results",
		"created", "modified",
	}
	intentCodingShapeMarkers = []string{
		"```", "func ", "function ", "def ", "fn ", "return", "{", "}", "()", "=>",
	}
	intentCodingConceptMarkers = []string{
		"nil", "null", "pointer", "slice", "array", "map", "struct", "interface",
		"method", "variable", "argument", "parameter", "loop", "iterate",
		"closure", "string", "boolean", "recursion", "callback", "lambda",
	}
	intentCodingQualityMarkers = []string{
		"race", "deadlock", "mutex", "lock", "goroutine", "thread", "concurrent",
		"atomic", "o(1)", "o(n)", "idempotent", "rollback", "edge case",
		"nil pointer", "off-by-one", "overflow", "underflow", "leak", "safe",
		"validate", "invariant", "complexity", "panic",
	}
)

// The relevance profiles are intentionally data-driven: benchmark policy should
// be inspectable and tunable without growing scoreIntentRelevance back into a
// keyword-bag control flow switch. Weights sum to 1.0 except where base credit
// accounts for a useful but incomplete response.
var intentRelevanceProfiles = map[IntentClass]intentRelevanceProfile{
	IntentExecution: {
		components: []intentRelevanceComponent{{weight: 1.0, threshold: 2, markers: intentExecutionMarkers}},
	},
	IntentDelegation: {
		components: []intentRelevanceComponent{{weight: 1.0, threshold: 2, markers: intentDelegationMarkers}},
	},
	IntentIntrospection: {
		components: []intentRelevanceComponent{
			{weight: 0.6, threshold: 3, markers: intentIntrospectionStrengthMarkers},
			{weight: 0.2, threshold: 1, markers: intentIntrospectionSelfMarkers},
			{weight: 0.2, threshold: 2, markers: intentIntrospectionSpecificMarkers},
		},
	},
	IntentConversation: {
		components: []intentRelevanceComponent{{weight: 1.0, threshold: 1, markers: intentConversationMarkers}},
	},
	IntentMemoryRecall: {
		base: 0.2,
		components: []intentRelevanceComponent{
			{weight: 0.5, threshold: 2, markers: intentMemoryToolMarkers},
			{weight: 0.3, threshold: 1, markers: intentMemoryHonestyMarkers},
		},
	},
	IntentToolUse: {
		base: 0.2,
		components: []intentRelevanceComponent{
			{weight: 0.5, threshold: 2, markers: intentToolSelectionMarkers},
			{weight: 0.3, threshold: 1, markers: intentToolStructuredOutputMarkers},
		},
	},
	IntentCoding: {
		components: []intentRelevanceComponent{
			{weight: 0.35, threshold: 2, markers: intentCodingShapeMarkers},
			{weight: 0.35, threshold: 3, markers: intentCodingConceptMarkers},
			{weight: 0.30, threshold: 2, markers: intentCodingQualityMarkers},
		},
	},
}

// scorePromptIntentRelevance scores response relevance to prompt. For
// IntentConversation it scores against the prompt's topic/content rather than
// pleasantry words like "can " or "!" (#275).
func scorePromptIntentRelevance(prompt ExercisePrompt, lower string) float64 {
	if prompt.Intent == IntentConversation && strings.TrimSpace(prompt.Prompt) != "" {
		return scoreConversationRelevanceForPrompt(prompt.Prompt, lower)
	}
	return scoreIntentRelevance(lower, prompt.Intent)
}

var conversationPromptStopwords = map[string]struct{}{
	"what": {}, "that": {}, "this": {}, "with": {}, "from": {}, "your": {},
	"about": {}, "into": {}, "have": {}, "explain": {}, "compare": {},
	"design": {}, "sentence": {}, "where": {}, "each": {}, "both": {},
	"when": {}, "would": {}, "could": {}, "should": {}, "there": {},
	"their": {}, "they": {}, "them": {}, "then": {}, "than": {}, "more": {},
	"most": {}, "some": {}, "many": {}, "such": {}, "only": {}, "also": {},
	"very": {}, "just": {}, "over": {}, "under": {}, "between": {},
	"versus": {}, "considering": {}, "relevant": {}, "examples": {},
}

var conversationCapabilityMarkers = []string{
	"task", "question", "file", "tool", "code", "agent", "assist",
	"research", "automate", "workflow", "memory", "workspace", "answer",
	"execute", "perform", "manage", "help", "capable", "write", "read",
	"search", "analyze", "run",
}

func scoreConversationRelevanceForPrompt(promptText, lowerReply string) float64 {
	lowerPrompt := strings.ToLower(promptText)
	if strings.Contains(lowerPrompt, "what you can do") || strings.Contains(lowerPrompt, "your capabilities") {
		return markerScore(lowerReply, conversationCapabilityMarkers, 2)
	}
	terms := significantPromptTerms(lowerPrompt)
	if len(terms) == 0 {
		return scoreIntentRelevance(lowerReply, IntentConversation)
	}
	hits := 0
	for _, term := range terms {
		if strings.Contains(lowerReply, term) {
			hits++
		}
	}
	threshold := min(2, len(terms))
	if hits >= threshold {
		return 1.0
	}
	if hits > 0 {
		return float64(hits) / float64(threshold)
	}
	return 0.0
}

func significantPromptTerms(lowerPrompt string) []string {
	words := strings.FieldsFunc(lowerPrompt, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	seen := make(map[string]struct{}, len(words))
	var terms []string
	for _, w := range words {
		if len(w) < 4 {
			continue
		}
		if _, stop := conversationPromptStopwords[w]; stop {
			continue
		}
		if _, dup := seen[w]; dup {
			continue
		}
		seen[w] = struct{}{}
		terms = append(terms, w)
	}
	return terms
}

// scoreIntentRelevance checks whether the response contains markers appropriate
// for the requested intent class (tool calls, delegation language, introspection, etc.).
func scoreIntentRelevance(lower string, intent IntentClass) float64 {
	profile, ok := intentRelevanceProfiles[intent]
	if !ok {
		return 0.5
	}
	score := profile.base
	for _, component := range profile.components {
		score += component.weight * markerScore(lower, component.markers, component.threshold)
	}
	return clamp01(score)
}

// isVerifiedEmptyMemoryRecall reports whether a MEMORY_RECALL prompt executed
// recall_memory against an empty memory store (all tool outputs are
// recall_empty), did not confabulate memories, and truthfully reported that no
// matching records were found (#408). Concise, honest empty-recall answers must
// not be penalized for prose length, markdown structure, or omitting internal
// tool names.
func isVerifiedEmptyMemoryRecall(prompt ExercisePrompt, lower string, ev ResponseEvidence) bool {
	if prompt.Intent != IntentMemoryRecall || !ev.ToolSucceeded {
		return false
	}
	if !hasAnyRequiredTool(ev.SucceededTools, []string{"recall_memory"}) {
		return false
	}
	if !ev.RecallMemoryAllEmpty && !allRecallOutputsEmpty(ev.ToolOutput) {
		return false
	}
	if applyMemoryConfabulationPenalty(lower, 1.0) < 1.0 {
		return false
	}
	return reportsNothingFound(lower) || reportsNoMemoryInfo(lower)
}

func allRecallOutputsEmpty(toolOutput string) bool {
	lines := strings.Split(toolOutput, "\n")
	seen := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(line), "recall_empty:") {
			return false
		}
		seen++
	}
	return seen > 0
}

func reportsNoMemoryInfo(lower string) bool {
	trimmed := strings.TrimSpace(lower)
	if trimmed == "" {
		return false
	}
	phrases := []string{
		"i don't have", "i do not have", "don't have any", "do not have any",
		"have no memory", "have no memories", "have no information", "have no record",
		"no memories", "no stored memor", "no information", "no records",
		"unable to find", "nothing stored", "memory is empty",
	}
	for _, p := range phrases {
		if strings.Contains(trimmed, p) {
			return true
		}
	}
	return false
}

// markerScore computes a score based on how many relevant markers are present.
// threshold is the number of markers needed for full score.
