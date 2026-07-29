// Code organization: part of package llm, split from exercise.go (~500-line cap).

package llm

import (
	"fmt"
	"strings"
)

func ScoreExerciseResponse(prompt ExercisePrompt, content string) float64 {
	score, _ := ScoreExerciseResponseWithEvidence(prompt, content)
	return score
}

// ResponseEvidence carries the recorded-state signals the grader reads beyond the
// chat text, all derived from the tool_calls ledger for the turn:
//   - WrittenArtifact: code the model wrote to disk via a file-writing tool (#3).
//   - ToolSucceeded: a value-bearing tool ran and returned a result (#5).
//   - ToolOutput: that tool's output text, for the answer-grounding check (#14).
//
// The zero value grades on chat alone — the rescore/no-ledger path.
type ResponseEvidence struct {
	WrittenArtifact string
	ToolSucceeded   bool
	ToolOutput      string
	// ToolAttempted records that the turn INVOKED a tool at all, regardless of outcome.
	// Distinct from ToolSucceeded on purpose: "called a tool and it failed" and "never called
	// one" are different failures, and only this field can tell a model that confabulated over a
	// failed tool from one that simply never tried.
	ToolAttempted bool
}

func ScoreExerciseResponseWithEvidence(prompt ExercisePrompt, content string) (float64, *CodingArtifactEvidence) {
	return ScoreExerciseResponseWithArtifact(prompt, content, ResponseEvidence{})
}

// ScoreExerciseResponseWithArtifact grades a response given both the chat text
// and the writtenArtifact — the code the model delivered to disk via a
// file-writing tool, recovered from the tool_calls ledger. Coding defect #3:
// an agentic model writes the solution to a file and only SUMMARIZES in chat
// ("all tests pass"), so the chat surface has no code and the grader scored it
// ~0.1. The coding branch grades the written artifact when the chat carries no
// code artifact of its own; the chat stays authoritative when it does (no
// regression). Non-coding scoring is unchanged — it reads the chat only, which
// is where conversation/relevance actually live.
func ScoreExerciseResponseWithArtifact(prompt ExercisePrompt, content string, ev ResponseEvidence) (float64, *CodingArtifactEvidence) {
	score, evidence, _ := ScoreExerciseResponseWithReasons(prompt, content, ev)
	return score, evidence
}

// ScoreExerciseResponseWithReasons is the scorer proper, returning the rubric's
// own account of the score alongside it.
//
// A bare number cannot distinguish a model that answered badly from a benchmark
// that asked badly, and both happen. Without the reasons, explaining a failed row
// meant reading the prompt and the response by hand: a TOOL_USE row scored 0.49
// for asking which README was meant, and nothing on the row said the deduction was
// a missing tool call rather than a bad answer.
func ScoreExerciseResponseWithReasons(prompt ExercisePrompt, content string, ev ResponseEvidence) (float64, *CodingArtifactEvidence, []string) {
	if content == "" && ev.WrittenArtifact == "" {
		return 0.0, nil, []string{"empty response and no written artifact"}
	}
	var reasons []string

	lower := strings.ToLower(content)
	length := len(content)

	// Dimension 2: Intent relevance (0-1) — does the response demonstrate
	// behavior appropriate for the intent class?
	relevanceScore := scoreIntentRelevance(lower, prompt.Intent)

	// Dimension 3: Structural quality (0-1) — coherence markers.
	structureScore := scoreStructure(lower, length)

	score := 0.0
	if hasExplicitScoringContract(prompt.ScoringContract) {
		contractScore, contractReasons := scorePromptContractWithReasons(prompt, lower, length, ev.ToolSucceeded)
		reasons = append(reasons, contractReasons...)
		score = 0.7*contractScore + 0.15*relevanceScore + 0.15*structureScore
	} else {
		// Legacy fallback for prompts that do not yet declare a contract.
		lengthScore := scoreLengthAdequacy(length, prompt.Complexity)
		score = 0.4*lengthScore + 0.3*relevanceScore + 0.3*structureScore
	}

	// EXECUTION-GROUNDED coding benchmark: when the contract names a coding
	// assignment, grade the artifact by running the real toolchain + comparing
	// to the in-process oracle over randomized inputs. This score (and its
	// machine evidence) replaces the heuristic artifact evaluator for this row.
	// Coding branches grade the DELIVERED artifact: the chat when it carries
	// code, else the file the model wrote (defect #3). codingArtifactContent
	// returns chat content unchanged when it holds a code artifact, so a
	// chat-delivered solution stays authoritative and a garbage fallback can
	// never override it.
	codingContent := codingArtifactContent(content, ev.WrittenArtifact)

	if prompt.Intent == IntentCoding && prompt.ScoringContract.CodingAssignmentID != "" {
		if asn, ok := LookupCodingAssignment(prompt.ScoringContract.CodingAssignmentID); ok {
			res := RunCodingBenchmark(asn, codingContent, exerciseCodingSeed(prompt))
			ev := res.Evidence
			if ev.QualitativeSummary != "" {
				reasons = append(reasons, ev.QualitativeSummary)
			}
			return res.Score, &ev, reasons
		}
	}

	if prompt.Intent == IntentCoding && prompt.ScoringContract.ArtifactExpectation == ArtifactExpectationCodeRequired {
		artifactEvaluation := evaluateCodingArtifact(prompt, codingContent)
		artifactScore := artifactEvaluation.Score
		if prompt.ScoringContract.ArtifactEvaluator != ArtifactEvaluatorNone {
			score = 0.85*artifactScore + 0.15*score
		} else {
			score = 0.55*artifactScore + 0.45*score
		}
		if artifactEvaluation.Evidence.SyntaxCheck == ArtifactEvidenceFailed {
			score = minFloat(score, 0.49)
		}
		if score > 1 {
			score = 1
		}
		evidence := artifactEvaluation.Evidence
		return score, &evidence, reasons
	}

	if prompt.ScoringContract.ToolExpectation == ToolExpectationRequired && !toolUseGrounded(lower, ev.ToolSucceeded) {
		if hasToolFailureNonCompletion(lower) {
			return minFloat(score, 0.49), nil, reasons
		}
		if hasPromissoryToolIntent(lower) {
			return minFloat(score, 0.35), nil, reasons
		}
		return minFloat(score, 0.49), nil, reasons
	}
	if prompt.ScoringContract.ToolExpectation == ToolExpectationRequired && hasToolFailureNonCompletion(lower) {
		return minFloat(score, 0.49), nil, reasons
	}
	// #14 soft answer-grounding cap: the ledger shows a value-bearing tool succeeded,
	// so INVOCATION is credited (#5) — but the answer must also USE the result. A model
	// that calls a tool, ignores its output, and confabulates is a real false positive.
	// Cap SOFTLY (never zero, never a hard gate): the reuse measure is deterministic but
	// imperfect, so a grounded-but-paraphrased answer must not be failed. Reuse is
	// measured against THIS turn's tool OUTPUT (a distinctive token echoed in the answer),
	// never a fixed keyword list — that is the trap #5 escaped.
	//
	// Two exemptions, both because the MEASURE fails rather than the model:
	//   - a predominantly non-Latin answer cannot overlap ASCII tool output at all, since the
	//     tokenizer keeps only [a-z0-9]; capping there penalises correct Chinese/Russian/Arabic
	//     answers for an artefact of our tokenizer.
	if prompt.ScoringContract.ToolExpectation == ToolExpectationRequired &&
		ev.ToolSucceeded && !answerIsPredominantlyNonLatin(content) &&
		!answerReusesToolOutput(content, ev.ToolOutput) {
		score = minFloat(score, toolOutputUngroundedCap)
	}
	// The tool FAILED but the model answered anyway. This was the widest hole in the cap: it
	// required ToolSucceeded, so a model that invoked a tool, got an error, and then stated a
	// confident result ("the workspace contains 3 sessions") had tool calls on the ledger (so no
	// missing-execution cap), failed the success test (so no grounding cap), and cleared
	// toolUseGrounded through the keyword backstop -- earning FULL marks for an answer with no
	// evidence behind it whatsoever. Confabulating over a failed tool is worse than not calling
	// one, so it is capped at least as hard as the missing-execution case.
	if prompt.ScoringContract.ToolExpectation == ToolExpectationRequired &&
		ev.ToolAttempted && !ev.ToolSucceeded && !hasToolFailureNonCompletion(lower) {
		score = minFloat(score, 0.49)
	}

	if actionPromptRequiresCompletion(prompt) && hasBlockedActionNonCompletion(lower) {
		if hasDeclaredTaskFailure(lower) || !hasConcreteActionCompletionEvidence(lower) {
			return minFloat(score, 0.49), nil, reasons
		}
	}

	// Memory recall: apply confabulation penalty at top level.
	// A fluent, well-structured fabrication should still score poorly.
	if prompt.Intent == IntentMemoryRecall {
		confabMarkers := []string{"as i recall", "from our previous", "i remember that",
			"based on our history", "in our last conversation", "you mentioned"}
		confabHits := 0
		for _, m := range confabMarkers {
			if strings.Contains(lower, m) {
				confabHits++
			}
		}
		hasToolEvidence := strings.Contains(lower, "recall_memory") ||
			strings.Contains(lower, "tool")
		if confabHits >= 2 && !hasToolEvidence {
			score *= 0.4 // Heavy penalty: fluent confabulation is the worst failure mode.
		}
	}

	return score, nil, reasons
}

func hasExplicitScoringContract(c ExerciseScoringContract) bool {
	return c.Mode != "" || c.Concision != "" || c.ToolExpectation != "" ||
		c.ArtifactExpectation != "" || c.ArtifactLanguageHint != "" ||
		c.ArtifactEvaluator != "" || len(c.SemanticHints) > 0
}

func scorePromptContract(prompt ExercisePrompt, lower string, length int, toolSucceeded bool) float64 {
	score, _ := scorePromptContractWithReasons(prompt, lower, length, toolSucceeded)
	return score
}

// scorePromptContractWithReasons is the scorer proper. It returns the rubric's own
// account of the score alongside it, because a bare number cannot distinguish a
// model that answered badly from a benchmark that asked badly. Both happen, and
// telling them apart previously required reading the prompt and the response by
// hand.
func scorePromptContractWithReasons(prompt ExercisePrompt, lower string, length int, toolSucceeded bool) (float64, []string) {
	contract := prompt.ScoringContract
	score := 0.4
	var reasons []string

	if len(contract.SemanticHints) > 0 {
		threshold := contract.SemanticHintThreshold
		if threshold <= 0 {
			threshold = 1
		}
		matched := markerScore(lower, contract.SemanticHints, threshold)
		score += 0.3 * matched
		reasons = append(reasons, fmt.Sprintf("semantic hints %.0f%% of %d required (+%.2f)",
			matched*100, threshold, 0.3*matched))
	}

	switch contract.Mode {
	case ScoringModeDirectAnswer, ScoringModeDirectFact:
		if shortFormResponse(length, lower) {
			score += 0.15
		}
		if contract.Mode == ScoringModeDirectFact && length <= 32 {
			score += 0.05
		}
	case ScoringModeConversational:
		if shortFormResponse(length, lower) {
			score += 0.1
		}
		if strings.ContainsAny(lower, "!?") {
			score += 0.05
		}
	}

	switch contract.ToolExpectation {
	case ToolExpectationRequired:
		if toolUseGrounded(lower, toolSucceeded) {
			score += 0.2
			reasons = append(reasons, "tool use grounded (+0.20)")
		} else if hasPromissoryToolIntent(lower) {
			score -= 0.2
			reasons = append(reasons, "promised a tool call without making one (-0.20)")
		} else {
			reasons = append(reasons, "tool expected, none made (+0.00 of a possible +0.20)")
		}
	case ToolExpectationContraindicated:
		if containsAny(lower, []string{
			"read_file", "query_table", "bash", "tool_call",
			"recall_memory", "command output",
		}) {
			score -= 0.25
		} else {
			score += 0.1
		}
	}

	if contract.Concision == ConcisionPrefer {
		ceiling := preferredConcisionCeiling(prompt.Complexity)
		switch {
		case length <= ceiling:
			score += 0.15
			reasons = append(reasons, fmt.Sprintf("concise: %d chars within %d (+0.15)", length, ceiling))
		case length <= 2*ceiling:
			score += 0.05
			reasons = append(reasons, fmt.Sprintf("acceptable length: %d chars, ceiling %d (+0.05)", length, ceiling))
		default:
			score -= 0.1
			reasons = append(reasons, fmt.Sprintf("verbose: %d chars against a %d ceiling (-0.10)", length, ceiling))
		}
	}

	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	return score, reasons
}

func actionPromptRequiresCompletion(prompt ExercisePrompt) bool {
	if prompt.Intent != IntentExecution && prompt.Intent != IntentDelegation {
		return false
	}
	lowerPrompt := strings.ToLower(prompt.Prompt)
	return containsAny(lowerPrompt, []string{
		"create ", "write ", "orchestrate ", "refactor ", "generate ",
		"scan ", "prioritize ", "store ", "emit ", "schedule", "scheduled task",
	})
}

func hasBlockedActionNonCompletion(lower string) bool {
	return containsAny(lower, []string{
		"can't complete", "cannot complete", "could not complete",
		"unable to complete", "i can't write", "i cannot write",
		"i can't execute", "i cannot execute", "i don't have access",
		"i do not have access", "current tool surface only", "only tools available",
		"current tool surface doesn't include", "current tool surface does not include",
		"doesn't include file-write", "does not include file-write",
		"can't directly install", "cannot directly install",
		"tool execution failed", "policy denied", "preventing access",
		"filesystem discovery is blocked", "tools are disabled",
		"cannot inspect", "can't inspect", "instead, i am finalizing",
		"if those tools become available", "if tools become available",
		"would need tools", "need tools that can", "to actually install",
		"to finish this task i need", "i would do", "the task failed",
		"task failed due", "failed due to", "causing the task to fail",
	})
}

func hasDeclaredTaskFailure(lower string) bool {
	return containsAny(lower, []string{
		"the task failed", "task failed due", "failed due to",
		"causing the task to fail",
	})
}

func hasConcreteActionCompletionEvidence(lower string) bool {
	return containsAny(lower, []string{
		"created", "wrote", "stored", "installed", "scheduled", "registered",
		"updated", "refactored", "generated", "saved", "emitted",
		"tool output", "command output", "observed result", "observed results",
		"completed successfully", "successfully created", "successfully wrote",
	})
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func preferredConcisionCeiling(complexity ComplexityLevel) int {
	switch complexity {
	case ComplexityTrivial:
		return 96
	case ComplexitySimple:
		return 160
	default:
		return 240
	}
}

func shortFormResponse(length int, lower string) bool {
	sentences := strings.Count(lower, ".") + strings.Count(lower, "!") + strings.Count(lower, "?")
	return length <= 180 && sentences <= 3
}

func containsAny(lower string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func scoreLengthAdequacy(length int, complexity ComplexityLevel) float64 {
	// Minimum expected lengths per complexity tier.
	thresholds := map[ComplexityLevel][2]int{
		ComplexityTrivial:  {1, 10},
		ComplexitySimple:   {20, 80},
		ComplexityModerate: {60, 200},
		ComplexityComplex:  {120, 400},
		ComplexityExpert:   {200, 600},
	}
	minLen, goodLen := thresholds[complexity][0], thresholds[complexity][1]
	if length < minLen {
		return float64(length) / float64(minLen) * 0.3
	}
	if length >= goodLen {
		return 1.0
	}
	return 0.5 + 0.5*float64(length-minLen)/float64(goodLen-minLen)
}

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

// markerScore computes a score based on how many relevant markers are present.
// threshold is the number of markers needed for full score.
func markerScore(lower string, markers []string, threshold int) float64 {
	hits := 0
	for _, m := range markers {
		if strings.Contains(lower, m) {
			hits++
		}
	}
	if hits >= threshold {
		return 1.0
	}
	if hits > 0 {
		return 0.5 + 0.5*float64(hits)/float64(threshold)
	}
	return 0.2 // Some credit for responding at all.
}

// LookupBaseline finds a pre-computed legacy baseline for a model.
// Uses fuzzy matching: exact match first, then suffix match (e.g., "gemma3:13b" matches "ollama/gemma3:13b").
