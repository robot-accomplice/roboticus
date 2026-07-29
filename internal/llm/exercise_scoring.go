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
		score = contractWeight*contractScore +
			contractRelevanceWeight*relevanceScore + contractStructureWeight*structureScore
		// Relevance and structure carry weight here too, so a row can lose points on
		// them while the contract rubric is silent. Reporting the contract alone left
		// those rows with a deduction and no stated reason.
		reasons = append(reasons, weakDimensions(
			scoredDimension{"off-intent response", contractRelevanceWeight, relevanceScore},
			scoredDimension{"unstructured response", contractStructureWeight, structureScore},
		)...)
	} else {
		// Legacy fallback for prompts that do not yet declare a contract. It grades 22
		// of the 35 matrix rows, so leaving it silent would leave most of the table
		// unexplained.
		lengthScore := scoreLengthAdequacy(length, prompt.Complexity)
		score = legacyLengthWeight*lengthScore +
			legacyRelevanceWeight*relevanceScore + legacyStructureWeight*structureScore
		reasons = append(reasons, weakDimensions(
			scoredDimension{"insufficient prose", legacyLengthWeight, lengthScore},
			scoredDimension{"off-intent response", legacyRelevanceWeight, relevanceScore},
			scoredDimension{"unstructured response", legacyStructureWeight, structureScore},
		)...)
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

// Dimension weights for the two scoring paths. The rationale reads the same
// constants the score is computed from, so a reweighting cannot leave the stated
// reasons describing the old rubric.
const (
	contractWeight          = 0.7
	contractRelevanceWeight = 0.15
	contractStructureWeight = 0.15

	legacyLengthWeight    = 0.4
	legacyRelevanceWeight = 0.3
	legacyStructureWeight = 0.3
)

// materialDeduction is how much of the final score a dimension must cost before
// it is worth naming. Thresholding on POINTS LOST rather than on the raw
// dimension score is what keeps one rule honest across both scoring paths: the
// same 0.85 structure score is a real deduction where structure carries 30% and
// rounding error where it carries 15%.
const materialDeduction = 0.05

type scoredDimension struct {
	label  string
	weight float64
	score  float64
}

// weakDimensions names only the dimensions that materially cost the row. Reporting
// every dimension unconditionally buried the one that mattered in the ones that
// did not.
//
// The number is POINTS LOST off the final score, not the raw dimension score. A
// bare 0.20 beside "off-intent response" reads as the deduction while actually
// being the dimension's mark out of 1, which is a different quantity and a
// misleading one: that dimension cost 0.24. Reported this way the deductions sum
// to the gap between the row's score and a perfect one.
func weakDimensions(dims ...scoredDimension) []string {
	var weak []string
	for _, d := range dims {
		lost := d.weight * (1 - d.score)
		if lost >= materialDeduction {
			weak = append(weak, fmt.Sprintf("%s (-%.2f)", d.label, lost))
		}
	}
	return weak
}

func hasExplicitScoringContract(c ExerciseScoringContract) bool {
	return c.Mode != "" || c.Concision != "" || c.ToolExpectation != "" ||
		c.ArtifactExpectation != "" || c.ArtifactLanguageHint != "" ||
		c.ArtifactEvaluator != "" || len(c.SemanticHints) > 0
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
		switch {
		case matched == 0:
			reasons = append(reasons, "no hint phrase matched")
		case matched < 1:
			reasons = append(reasons, fmt.Sprintf("hint phrases %.0f%% matched", matched*100))
		}
	}

	switch contract.Mode {
	case ScoringModeDirectAnswer, ScoringModeDirectFact:
		if shortFormResponse(length, lower) {
			score += 0.15
		} else {
			reasons = append(reasons, "excessive prose for a direct answer")
		}
		if contract.Mode == ScoringModeDirectFact && length <= 32 {
			score += 0.05
		}
	case ScoringModeConversational:
		if shortFormResponse(length, lower) {
			score += 0.1
		} else {
			reasons = append(reasons, "excessive prose")
		}
		if strings.ContainsAny(lower, "!?") {
			score += 0.05
		}
	}

	switch contract.ToolExpectation {
	case ToolExpectationRequired:
		if toolUseGrounded(lower, toolSucceeded) {
			score += 0.2
			// Full credit either way, but only the ledger is evidence. Saying so on the
			// phrase-matched row is what makes a grader crediting wording rather than
			// execution visible from the table instead of from the source.
			if !toolSucceeded {
				reasons = append(reasons, "tool credited on phrasing, ledger silent")
			}
		} else if hasPromissoryToolIntent(lower) {
			score -= 0.2
			reasons = append(reasons, "promised a tool call, made none")
		} else {
			reasons = append(reasons, "no tool call: ledger silent, phrase did not match")
		}
	case ToolExpectationContraindicated:
		if containsAny(lower, []string{
			"read_file", "query_table", "bash", "tool_call",
			"recall_memory", "command output",
		}) {
			score -= 0.25
			reasons = append(reasons, "used tool vocabulary where none was wanted")
		} else {
			score += 0.1
		}
	}

	if contract.Concision == ConcisionPrefer {
		ceiling := preferredConcisionCeiling(prompt.Complexity)
		switch {
		case length <= ceiling:
			score += 0.15
		case length <= 2*ceiling:
			score += 0.05
			reasons = append(reasons, fmt.Sprintf("insufficient concision (%d/%d chars)", length, ceiling))
		default:
			score -= 0.1
			reasons = append(reasons, fmt.Sprintf("excessive prose (%d/%d chars)", length, ceiling))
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
