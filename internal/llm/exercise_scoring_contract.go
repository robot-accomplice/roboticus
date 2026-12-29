// Code organization: part of package llm, split from exercise_scoring.go (~500-line cap):
// explicit prompt-contract scoring and concision helpers.
package llm

import (
	"fmt"
	"strings"
)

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
