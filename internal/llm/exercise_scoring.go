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
	if content == "" && ev.WrittenArtifact == "" {
		return 0.0, nil, []string{"empty response and no written artifact"}
	}
	var reasons []string
	if ev.LedgerFault != "" {
		reasons = append(reasons, ev.LedgerFault)
	}
	// Stated on the row for the same reason LedgerFault is: the number alone cannot distinguish a
	// model that answered badly from a framework that would not let it answer, and the row is the
	// only place an operator looks.
	if ev.FrameworkFault != "" {
		reasons = append(reasons, ev.FrameworkFault)
	}

	lower := strings.ToLower(content)
	length := len(content)

	// Dimension 2: Intent relevance (0-1) — does the response demonstrate
	// behavior appropriate for the intent class?
	relevanceScore := scoreIntentRelevance(lower, prompt.Intent)

	// Dimension 3: Structural quality (0-1) — coherence markers.
	structureScore := scoreStructure(lower, length)

	score := 0.0
	if hasExplicitScoringContract(prompt.ScoringContract) {
		// A contract declares what the prompt is testing, so it IS the rubric. The intent
		// and structure heuristics predate contracts and, measured against 45 recorded
		// contract-graded responses, are noise on top of one: relevance disagreed with a
		// perfect contract score on 38 of them and structure on all 45. They are lexicons,
		// so they score vocabulary rather than correctness. "It's 17:38 on Thursday, July
		// 29, 2026, in a UTC+2 timezone." scored 0.20 relevance, "Hello!" 0.20, "4" 0.36,
		// and every oracle-verified coding solution between 0.64 and 0.81 -- correct answers
		// marked down for being terse and natural. Structure never awarded full marks to
		// anything, which makes it a flat tax rather than a discriminator. Together they
		// docked 30% of every contract row for word choice, which is what made TOOL_USE look
		// consistently poor on top of its ceiling.
		contractScore, contractReasons := scorePromptContractWithReasons(prompt, lower, length, ev)
		reasons = append(reasons, contractReasons...)
		score = contractScore
	} else {
		// Legacy fallback for prompts that do not yet declare a contract. It grades 22
		// of the 35 matrix rows, so leaving it silent would leave most of the table
		// unexplained.
		lengthScore := scoreLengthAdequacy(length, prompt.Complexity)
		score = legacyLengthWeight*lengthScore +
			legacyRelevanceWeight*relevanceScore + legacyStructureWeight*structureScore
		reasons = append(reasons, weakDimensions(len(reasons),
			scoredDimension{"insufficient prose", legacyLengthWeight, lengthScore},
			scoredDimension{"off-intent response", legacyRelevanceWeight, relevanceScore},
			scoredDimension{"unstructured response", legacyStructureWeight, structureScore},
		)...)
	}

	// A scored row that lost points must always say something. Both paths report only
	// deductions above the reporting floor, so a row can shed several small amounts and reach
	// here with nothing itemized: a real 0.93 row printed "no grading rationale recorded",
	// which reads as a defect in the scorer rather than what it is, a spread of losses too
	// small to name individually. That string is reserved for a genuine scorer gap, so this
	// closes the only honest way to reach it.
	if len(reasons) == 0 && score < contractFullMarks {
		reasons = append(reasons, fmt.Sprintf("below full marks (-%.2f), no single deduction above the reporting floor", 1-score))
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
			score = capScore(score, 0.49, &reasons, "capped: artifact does not parse")
		}
		if score > 1 {
			score = 1
		}
		evidence := artifactEvaluation.Evidence
		return score, &evidence, reasons
	}

	if prompt.ScoringContract.ToolExpectation == ToolExpectationRequired && !toolUseGrounded(lower, ev.ToolSucceeded, ev.LedgerConsulted) {
		if hasToolFailureNonCompletion(lower) {
			return capScore(score, 0.49, &reasons, "capped: tool required, and the answer reports it did not complete"), nil, reasons
		}
		if hasPromissoryToolIntent(lower) {
			return capScore(score, 0.35, &reasons, "capped: promised a tool call and made none"), nil, reasons
		}
		return capScore(score, 0.49, &reasons, "capped: tool required, none evidenced"), nil, reasons
	}
	if prompt.ScoringContract.ToolExpectation == ToolExpectationRequired && hasToolFailureNonCompletion(lower) {
		return capScore(score, 0.49, &reasons, "capped: tool required, and the answer reports it did not complete"), nil, reasons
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
		score = capScore(score, toolOutputUngroundedCap, &reasons,
			"capped: the tool succeeded but the answer does not use its output")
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
		score = capScore(score, 0.49, &reasons,
			"capped: answered confidently over a tool call that FAILED")
	}

	if actionPromptRequiresCompletion(prompt) && hasBlockedActionNonCompletion(lower) {
		if hasDeclaredTaskFailure(lower) || !hasConcreteActionCompletionEvidence(lower) {
			return capScore(score, 0.49, &reasons,
				"capped: the action was blocked and no completion is evidenced"), nil, reasons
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

// scorePromptContractWithReasons is the scorer proper. It returns the rubric's own
// account of the score alongside it, because a bare number cannot distinguish a
// model that answered badly from a benchmark that asked badly. Both happen, and
// telling them apart previously required reading the prompt and the response by
// hand.
func scorePromptContractWithReasons(prompt ExercisePrompt, lower string, length int, ev ResponseEvidence) (float64, []string) {
	contract := prompt.ScoringContract
	toolSucceeded := ev.ToolSucceeded
	score := contractBaseScore
	// The most a response CAN earn under this contract, accumulated alongside what it did earn.
	// A contract awards only the terms it declares, so one declaring a tool expectation and
	// nothing else topped out at 0.60, and after the 0.7 contract weight a flawless answer on
	// TOOL_USE:C1-C4 scored 0.72, a D, for every model that has ever run the matrix. That is a
	// rubric unable to express a correct answer, not a measurement of anything. Normalizing by the
	// achievable maximum makes a perfect response score 1.0 under ANY contract shape, so a rubric
	// gains no ceiling from the terms it happens to leave out.
	best := contractBaseScore
	var reasons []string

	if len(contract.SemanticHints) > 0 {
		threshold := contract.SemanticHintThreshold
		if threshold <= 0 {
			threshold = 1
		}
		matched := markerScore(lower, contract.SemanticHints, threshold)
		score += contractHintsWeight * matched
		best += contractHintsWeight
		switch {
		case matched == 0:
			reasons = append(reasons, "no hint phrase matched")
		case matched < 1:
			reasons = append(reasons, fmt.Sprintf("hint phrases %.0f%% matched", matched*100))
		}
	}

	switch contract.Mode {
	case ScoringModeDirectAnswer, ScoringModeDirectFact:
		best += contractDirectFormWeight
		if shortFormResponse(length, lower) {
			score += contractDirectFormWeight
		} else {
			reasons = append(reasons, "excessive prose for a direct answer")
		}
		if contract.Mode == ScoringModeDirectFact {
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
			reasons = append(reasons, "excessive prose")
		}
		if strings.ContainsAny(lower, "!?") {
			score += contractWarmthWeight
		}
	}

	switch contract.ToolExpectation {
	case ToolExpectationRequired:
		best += contractToolWeight
		if toolUseGrounded(lower, toolSucceeded, ev.LedgerConsulted) {
			score += contractToolWeight
			// Full credit either way, but only the ledger is evidence. Saying so on the
			// phrase-matched row is what makes a grader crediting wording rather than
			// execution visible from the table instead of from the source.
			if !toolSucceeded {
				reasons = append(reasons, "tool credited on phrasing, ledger silent")
			}
		} else if hasPromissoryToolIntent(lower) {
			score -= contractToolWeight
			reasons = append(reasons, "promised a tool call, made none")
		} else {
			// State what the LEDGER recorded rather than the two-signal compound the
			// reader has to decode. "ledger silent, phrase did not match" left the
			// question a rationale exists to answer, whether a tool ran at all, to be
			// reconstructed from the response text: a row read "no tool call" for an
			// answer listing real workspace filenames, and telling a model that never
			// tried from a ledger that missed the call meant recognizing the filenames
			// by hand. ToolAttempted is recorded and answers it outright.
			reasons = append(reasons, toolLedgerFinding(ev))
		}
	case ToolExpectationContraindicated:
		best += contractNoToolWeight
		if containsAny(lower, []string{
			"read_file", "query_table", "bash", "tool_call",
			"recall_memory", "command output",
		}) {
			score -= contractSpuriousToolPenalty
			reasons = append(reasons, "used tool vocabulary where none was wanted")
		} else {
			score += contractNoToolWeight
		}
	}

	if contract.Concision == ConcisionPrefer {
		best += contractConcisionWeight
		ceiling := preferredConcisionCeiling(prompt.Complexity)
		switch {
		case length <= ceiling:
			score += contractConcisionWeight
		case length <= 2*ceiling:
			score += contractPartialConcisionWeight
			reasons = append(reasons, fmt.Sprintf("insufficient concision (%d/%d chars)", length, ceiling))
		default:
			score -= contractVerbosityPenalty
			reasons = append(reasons, fmt.Sprintf("excessive prose (%d/%d chars)", length, ceiling))
		}
	}

	if best > 0 {
		score /= best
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
