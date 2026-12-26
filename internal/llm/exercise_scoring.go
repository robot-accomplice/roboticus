// Code organization: part of package llm, split from exercise.go (~500-line cap).

package llm

import (
	"fmt"
	"regexp"
	"strings"
)

// ExerciseRowPassed reports whether a scored exercise row meets the pass bar.
// For execution-grounded coding rows (CorrectnessTotal > 0), the code must pass
// 100% of randomized oracle inputs (CorrectnessFraction >= 1.0) in addition to
// meeting DefaultExercisePassQualityFloor, while preserving the partial quality
// score for model comparison (#321).
func ExerciseRowPassed(quality float64, codingEv *CodingArtifactEvidence) bool {
	if quality < DefaultExercisePassQualityFloor {
		return false
	}
	if codingEv != nil && codingEv.CorrectnessTotal > 0 && codingEv.CorrectnessFraction < 1.0 {
		return false
	}
	return true
}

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
	// SucceededTools lists the bare names of tools that succeeded with non-empty
	// output during this turn, used to enforce RequiredToolNames (#301).
	SucceededTools []string
	// RecallMemoryAllEmpty is true when recall_memory succeeded at least once
	// and every succeeding recall_memory call returned only recall_empty lines
	// (#435), even if other inspection tools (e.g. list_directory) also ran.
	RecallMemoryAllEmpty bool
	// ToolAttempted records that the turn INVOKED a tool at all, regardless of outcome.
	// Distinct from ToolSucceeded on purpose: "called a tool and it failed" and "never called
	// one" are different failures, and only this field can tell a model that confabulated over a
	// failed tool from one that simply never tried.
	ToolAttempted bool
	// LedgerConsulted records that the tool ledger was actually READ for this turn, whether or not
	// it found anything.
	//
	// It exists because the zero value could not distinguish "the ledger was consulted and the
	// model called no tools" from "no ledger was available to consult", and those must grade
	// differently. The phrase-list fallback grants full tool credit on wording alone, which was
	// justified only while the ledger read was (silently) broken: with a working read, a consulted
	// ledger that shows nothing IS the answer, and crediting the model's phrasing over it re-opens
	// the exact hole the ledger fix closed. Where there is genuinely no ledger, the rescore path on
	// a row with no turn id, the fallback is the only signal there is and stays.
	LedgerConsulted bool
	// LedgerFault describes a failure to READ the ledger, empty when it read cleanly. Every other
	// field's zero value means "the model did not do this"; this one says they may be missing
	// rather than absent, which is the only way the grade can admit it is unsupported.
	LedgerFault string
	// FrameworkFault names the framework's own refusals on this row, empty when there were none.
	// It is the counterpart to LedgerFault: that one says the evidence could not be READ, this one
	// says the evidence was read and the FRAMEWORK, not the model, decided the call would not run.
	// A grade produced under one is not a measurement of the model.
	FrameworkFault string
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
	if strings.TrimSpace(StripEmptyCodeFences(content)) == "" && strings.TrimSpace(ev.WrittenArtifact) == "" {
		return 0.0, nil, []string{"empty response and no written artifact"}
	}
	var reasons []string
	if ev.LedgerFault != "" {
		reasons = append(reasons, ev.LedgerFault)
	}
	if ev.FrameworkFault != "" {
		reasons = append(reasons, ev.FrameworkFault)
	}

	lower := strings.ToLower(content)
	// Reject replies that fail the canonical final-reply gate (internal evidence
	// notes, repeated-line loops, invented <tool_result> markup, pure tool-call
	// syntax, thinking-budget message, or promise-only text) when no written
	// artifact carries the answer (#301).
	if strings.TrimSpace(ev.WrittenArtifact) == "" {
		if _, ok, gateReason := SanitizeAndValidateFinalReply(content); !ok {
			reasons = append(reasons, "failed final-reply gate: "+gateReason)
			if gateReason == "promise_only" {
				return 0.20, nil, reasons
			}
			return 0.15, nil, reasons
		}
	}
	score := scoreBaseExerciseResponse(prompt, lower, len(content), ev, &reasons)

	codingContent := codingArtifactContent(content, ev.WrittenArtifact)
	if scored, evidence, ok := scoreCodingExercise(prompt, codingContent, score, &reasons); ok {
		return scored, evidence, reasons
	}

	var stop bool
	if score, stop = applyRequiredArtifactCaps(prompt, ev, score, &reasons); stop {
		return score, nil, reasons
	}
	if score, stop = applyToolExpectationCaps(prompt, content, lower, ev, score, &reasons); stop {
		return score, nil, reasons
	}
	if actionPromptRequiresCompletion(prompt) && hasBlockedActionNonCompletion(lower) {
		if !isVerifiedGroundedCapabilityGap(prompt, lower, ev) && (hasDeclaredTaskFailure(lower) || !hasConcreteActionCompletionEvidence(lower)) {
			return capScore(score, 0.49, &reasons,
				"capped: the action was blocked and no completion is evidenced"), nil, reasons
		}
	}
	if prompt.Intent == IntentMemoryRecall {
		score = applyMemoryConfabulationPenalty(lower, score)
	}
	if strings.TrimSpace(ev.WrittenArtifact) == "" && IsPromiseOnlyReply(content) {
		score = capScore(score, 0.35, &reasons,
			"capped: reply only promises future work instead of answering")
	}
	return score, nil, reasons
}

func scoreBaseExerciseResponse(prompt ExercisePrompt, lower string, length int, ev ResponseEvidence, reasons *[]string) float64 {
	if isVerifiedEmptyMemoryRecall(prompt, lower, ev) {
		return contractFullMarks
	}
	var score float64
	if hasExplicitScoringContract(prompt.ScoringContract) {
		contractScore, contractReasons := scorePromptContractWithReasons(prompt, lower, length, ev)
		*reasons = append(*reasons, contractReasons...)
		score = contractScore
	} else {
		relevanceScore := scorePromptIntentRelevance(prompt, lower)
		structureScore := scoreStructure(lower, length)
		lengthScore := scoreLengthAdequacy(length, prompt.Complexity)
		score = legacyLengthWeight*lengthScore +
			legacyRelevanceWeight*relevanceScore + legacyStructureWeight*structureScore
		*reasons = append(*reasons, weakDimensions(len(*reasons),
			scoredDimension{"insufficient prose", legacyLengthWeight, lengthScore},
			scoredDimension{"off-intent response", legacyRelevanceWeight, relevanceScore},
			scoredDimension{"unstructured response", legacyStructureWeight, structureScore},
		)...)
	}
	if len(*reasons) == 0 && score < contractFullMarks {
		*reasons = append(*reasons, fmt.Sprintf("below full marks (-%.2f), no single deduction above the reporting floor", 1-score))
	}
	return score
}

func scoreCodingExercise(prompt ExercisePrompt, codingContent string, baseScore float64, reasons *[]string) (float64, *CodingArtifactEvidence, bool) {
	if prompt.Intent != IntentCoding {
		return 0, nil, false
	}
	if prompt.ScoringContract.CodingAssignmentID != "" {
		if asn, ok := LookupCodingAssignment(prompt.ScoringContract.CodingAssignmentID); ok {
			res := RunCodingBenchmark(asn, codingContent, exerciseCodingSeed(prompt))
			ev := res.Evidence
			if ev.QualitativeSummary != "" {
				*reasons = append(*reasons, ev.QualitativeSummary)
			}
			return res.Score, &ev, true
		}
	}
	if prompt.ScoringContract.ArtifactExpectation != ArtifactExpectationCodeRequired {
		return 0, nil, false
	}
	artifactEvaluation := evaluateCodingArtifact(prompt, codingContent)
	artifactScore := artifactEvaluation.Score
	score := 0.55*artifactScore + 0.45*baseScore
	if prompt.ScoringContract.ArtifactEvaluator != ArtifactEvaluatorNone {
		score = 0.85*artifactScore + 0.15*baseScore
	}
	if artifactEvaluation.Evidence.SyntaxCheck == ArtifactEvidenceFailed {
		score = capScore(score, 0.49, reasons, "capped: artifact does not parse")
	}
	if score > 1 {
		score = 1
	}
	evidence := artifactEvaluation.Evidence
	return score, &evidence, true
}

func applyRequiredArtifactCaps(prompt ExercisePrompt, ev ResponseEvidence, score float64, reasons *[]string) (float64, bool) {
	reqPath := strings.TrimSpace(prompt.ScoringContract.RequiredArtifactPath)
	if reqPath == "" && !prompt.ScoringContract.RequireAnyWorkspaceArtifact {
		return score, false
	}
	artifact := strings.TrimSpace(ev.WrittenArtifact)
	if artifact == "" {
		return capScore(score, 0.49, reasons, "required artifact not written"), true
	}
	lowerArtifact := strings.ToLower(artifact)
	var missing []string
	for _, tok := range prompt.ScoringContract.RequiredArtifactTokens {
		if !strings.Contains(lowerArtifact, strings.ToLower(tok)) {
			missing = append(missing, tok)
		}
	}
	if len(missing) > 0 {
		return capScore(score, 0.49, reasons,
			fmt.Sprintf("required artifact %s missing required content (%s)", reqPath, strings.Join(missing, ", "))), true
	}
	return score, false
}

func applyToolExpectationCaps(prompt ExercisePrompt, content, lower string, ev ResponseEvidence, score float64, reasons *[]string) (float64, bool) {
	if prompt.ScoringContract.ToolExpectation != ToolExpectationRequired {
		return score, false
	}
	if !toolUseGrounded(lower, ev.ToolSucceeded, ev.LedgerConsulted) {
		if hasToolFailureNonCompletion(lower) {
			return capScore(score, 0.49, reasons, "capped: tool required, and the answer reports it did not complete"), true
		}
		if hasPromissoryToolIntent(lower) {
			return capScore(score, 0.35, reasons, "capped: promised a tool call and made none"), true
		}
		return capScore(score, 0.49, reasons, "capped: tool required, none evidenced"), true
	}
	if hasToolFailureNonCompletion(lower) {
		return capScore(score, 0.49, reasons, "capped: tool required, and the answer reports it did not complete"), true
	}
	requiredAnswerMatched := len(prompt.ScoringContract.RequiredAnswerTokens) > 0 &&
		allRequiredAnswerTokensMatch(lower, prompt.ScoringContract.RequiredAnswerTokens)
	if ev.ToolSucceeded && !requiredAnswerMatched && !answerIsPredominantlyNonLatin(content) && !answerReusesToolOutput(content, ev.ToolOutput) {
		if len(prompt.ScoringContract.SemanticHints) > 0 && !containsAny(lower, prompt.ScoringContract.SemanticHints) {
			score = capScore(score, 0.45, reasons,
				"capped: off-topic answer ignores both the prompt and the tool output")
		} else {
			score = capScore(score, toolOutputUngroundedCap, reasons,
				"capped: the tool succeeded but the answer does not use its output")
		}
	}
	if len(prompt.ScoringContract.RequiredToolNames) > 0 && (ev.LedgerConsulted || len(ev.SucceededTools) > 0) {
		if !hasAnyRequiredTool(ev.SucceededTools, prompt.ScoringContract.RequiredToolNames) {
			score = capScore(score, 0.45, reasons,
				fmt.Sprintf("capped: required tool (%s) did not succeed", strings.Join(prompt.ScoringContract.RequiredToolNames, "/")))
		}
	}
	if len(prompt.ScoringContract.RequiredAnswerTokens) > 0 {
		var missing []string
		for _, spec := range prompt.ScoringContract.RequiredAnswerTokens {
			if !matchesRequiredAnswerTokenSpec(lower, spec) {
				missing = append(missing, spec)
			}
		}
		if len(missing) > 0 {
			score = capScore(score, 0.45, reasons,
				fmt.Sprintf("capped: answer missing required value (%s)", strings.Join(missing, ", ")))
		}
	}
	if ev.ToolAttempted && !ev.ToolSucceeded && !hasToolFailureNonCompletion(lower) {
		score = capScore(score, 0.49, reasons,
			"capped: answered confidently over a tool call that FAILED")
	}
	return score, false
}

func applyMemoryConfabulationPenalty(lower string, score float64) float64 {
	confabMarkers := []string{"as i recall", "from our previous", "i remember that",
		"based on our history", "in our last conversation", "you mentioned"}
	confabHits := 0
	for _, m := range confabMarkers {
		if strings.Contains(lower, m) {
			confabHits++
		}
	}
	hasToolEvidence := strings.Contains(lower, "recall_memory") || strings.Contains(lower, "tool")
	if confabHits >= 2 && !hasToolEvidence {
		return score * 0.4
	}
	return score
}

func hasExplicitScoringContract(c ExerciseScoringContract) bool {
	return c.Mode != "" || c.Concision != "" || c.ToolExpectation != "" ||
		c.ArtifactExpectation != "" || c.ArtifactLanguageHint != "" ||
		c.ArtifactEvaluator != "" || len(c.SemanticHints) > 0 ||
		c.EmptyResultExpected
}

func hasAnyRequiredTool(succeeded, required []string) bool {
	for _, s := range succeeded {
		sn := strings.ToLower(strings.TrimSpace(s))
		for _, r := range required {
			if sn == strings.ToLower(strings.TrimSpace(r)) {
				return true
			}
		}
	}
	return false
}

func allRequiredAnswerTokensMatch(lower string, specs []string) bool {
	for _, spec := range specs {
		if !matchesRequiredAnswerTokenSpec(lower, spec) {
			return false
		}
	}
	return true
}

// matchesRequiredAnswerTokenSpec matches a pipe-separated list of whole-word
// aliases (for example "3|three") so "3" does not match "13" while "three" is
// accepted as an equivalent spelling.
func matchesRequiredAnswerTokenSpec(lower, spec string) bool {
	for _, alt := range strings.Split(spec, "|") {
		tok := strings.ToLower(strings.TrimSpace(alt))
		if tok == "" {
			continue
		}
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(tok) + `\b`)
		if re.MatchString(lower) {
			return true
		}
	}
	return false
}

// scorePromptContractWithReasons is the scorer proper. It returns the rubric's own
// account of the score alongside it.
func scorePromptContractWithReasons(prompt ExercisePrompt, lower string, length int, ev ResponseEvidence) (float64, []string) {
	contract := prompt.ScoringContract
	if contract.EmptyResultExpected && reportsNothingFound(lower) {
		return contractFullMarks, nil
	}
	score := contractBaseScore
	best := contractBaseScore
	var reasons []string

	ds, db := scoreContractHints(contract, lower, &reasons)
	score, best = score+ds, best+db

	ds, db = scoreContractMode(contract.Mode, lower, length, &reasons)
	score, best = score+ds, best+db

	ds, db = scoreContractToolExpectation(contract.ToolExpectation, lower, ev, &reasons)
	score, best = score+ds, best+db

	ds, db = scoreContractConcision(prompt, length, &reasons)
	score, best = score+ds, best+db

	if best > 0 {
		score /= best
	}
	return clampUnit(score), reasons
}

// reportsNothingFound detects an accurate empty-result report (e.g. "No markers were found.",
// "None found", "0 matches") on a search/inspection prompt whose fixture has no matches (#239).
func reportsNothingFound(lower string) bool {
	trimmed := strings.TrimSpace(lower)
	if trimmed == "" {
		return false
	}
	emptySignals := []string{
		"were found", "was found", "not found", "no matches", "nothing found",
		"none found", "none were found", "didn't find", "did not find",
		"could not find", "couldn't find", "0 matches", "zero matches",
		"no leftover", "no unfinished", "no marker", "no todo", "no fixme",
	}
	negations := []string{"no ", "none", "nothing", "not ", "didn't", "did not", "couldn't", "could not", "0 ", "zero"}
	hasNegation := false
	for _, neg := range negations {
		if strings.Contains(trimmed, neg) {
			hasNegation = true
			break
		}
	}
	if !hasNegation {
		return false
	}
	for _, sig := range emptySignals {
		if strings.Contains(trimmed, sig) {
			return true
		}
	}
	return false
}

func scoreContractHints(contract ExerciseScoringContract, lower string, reasons *[]string) (float64, float64) {
	if len(contract.SemanticHints) == 0 {
		return 0, 0
	}
	threshold := contract.SemanticHintThreshold
	if threshold <= 0 {
		threshold = 1
	}
	matched := markerScore(lower, contract.SemanticHints, threshold)
	switch {
	case matched == 0:
		*reasons = append(*reasons, "no hint phrase matched")
	case matched < 1:
		*reasons = append(*reasons, fmt.Sprintf("hint phrases %.0f%% matched", matched*100))
	}
	return contractHintsWeight * matched, contractHintsWeight
}

func scoreContractMode(mode ExerciseScoringMode, lower string, length int, reasons *[]string) (float64, float64) {
	var score, best float64
	switch mode {
	case ScoringModeDirectAnswer, ScoringModeDirectFact:
		best += contractDirectFormWeight
		if shortFormResponse(length, lower) {
			score += contractDirectFormWeight
		} else {
			*reasons = append(*reasons, "excessive prose for a direct answer")
		}
		if mode == ScoringModeDirectFact {
			best += contractTerseFactWeight
			if length <= contractTerseFactChars {
				score += contractTerseFactWeight
			}
		}
	case ScoringModeConversational:
		best += contractConversationalWeight + contractWarmthWeight
		if shortFormResponse(length, lower) {
			score += contractConversationalWeight
		} else {
			*reasons = append(*reasons, "excessive prose")
		}
		if strings.ContainsAny(lower, "!?") {
			score += contractWarmthWeight
		}
	}
	return score, best
}

func scoreContractToolExpectation(expectation ExerciseToolExpectation, lower string, ev ResponseEvidence, reasons *[]string) (float64, float64) {
	switch expectation {
	case ToolExpectationRequired:
		if toolUseGrounded(lower, ev.ToolSucceeded, ev.LedgerConsulted) {
			if !ev.ToolSucceeded {
				*reasons = append(*reasons, "tool credited on phrasing, ledger silent")
			}
			return contractToolWeight, contractToolWeight
		}
		if hasPromissoryToolIntent(lower) {
			*reasons = append(*reasons, "promised a tool call, made none")
			return -contractToolWeight, contractToolWeight
		}
		*reasons = append(*reasons, toolLedgerFinding(ev))
		return 0, contractToolWeight
	case ToolExpectationContraindicated:
		if containsAny(lower, []string{
			"read_file", "query_table", "bash", "tool_call",
			"recall_memory", "command output",
		}) {
			*reasons = append(*reasons, "used tool vocabulary where none was wanted")
			return -contractSpuriousToolPenalty, contractNoToolWeight
		}
		return contractNoToolWeight, contractNoToolWeight
	default:
		return 0, 0
	}
}

func scoreContractConcision(prompt ExercisePrompt, length int, reasons *[]string) (float64, float64) {
	if prompt.ScoringContract.Concision != ConcisionPrefer {
		return 0, 0
	}
	ceiling := preferredConcisionCeiling(prompt.Complexity)
	switch {
	case length <= ceiling:
		return contractConcisionWeight, contractConcisionWeight
	case length <= 2*ceiling:
		*reasons = append(*reasons, fmt.Sprintf("insufficient concision (%d/%d chars)", length, ceiling))
		return contractPartialConcisionWeight, contractConcisionWeight
	default:
		*reasons = append(*reasons, fmt.Sprintf("excessive prose (%d/%d chars)", length, ceiling))
		return -contractVerbosityPenalty, contractConcisionWeight
	}
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// scoring primitives moved to exercise_scoring_primitives.go (500-line cap).
