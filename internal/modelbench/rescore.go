package modelbench

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// RescoreRequest filters persisted benchmark rows for rescoring.
type RescoreRequest struct {
	Models []string
	RunID  string
	DryRun bool
}

// RescorePreview describes one row whose persisted score would change.
type RescorePreview struct {
	ID         string  `json:"id"`
	RunID      string  `json:"run_id"`
	Model      string  `json:"model"`
	Prompt     string  `json:"prompt"`
	OldQuality float64 `json:"old_quality"`
	NewQuality float64 `json:"new_quality"`
	OldPassed  bool    `json:"old_passed"`
	NewPassed  bool    `json:"new_passed"`
	OldClass   string  `json:"old_class"`
	NewClass   string  `json:"new_class"`
}

// RescoreResult summarizes persisted benchmark rescore work.
type RescoreResult struct {
	TotalRows      int              `json:"total_rows"`
	QualityChanged int              `json:"quality_changed"`
	PassFlips      int              `json:"pass_flips"`
	Updated        int              `json:"updated"`
	DryRun         bool             `json:"dry_run"`
	PreviewChanges []RescorePreview `json:"preview_changes"`
	ScoringRegime  string           `json:"scoring_regime"`
	FilteredModels []string         `json:"filtered_models"`
	FilteredRunID  string           `json:"filtered_run_id"`
	// MatrixMisses counts rows whose persisted prompt matches NO current matrix row. Such a row
	// resolves to a zero-value scoring contract, which silently disqualifies it from the coding
	// oracle and hands it to the retired lexicons. It is reported because a rescore that regrades
	// under the wrong rubric while labelling itself with the right one is worse than no rescore.
	MatrixMisses int `json:"matrix_misses"`
	// UnmatchedPrompts samples the offending prompts so the mismatch is diagnosable without a
	// separate DB query. Capped: the count is the signal, the sample is the lead.
	UnmatchedPrompts []string `json:"unmatched_prompts,omitempty"`
	// EvidenceReaped counts rows kept at their original grade because retention has deleted the
	// turn they were graded on. Regrading them would grade on less evidence than the original, and
	// the write cannot be undone.
	EvidenceReaped int `json:"evidence_reaped"`
}

// ErrRescoreMatrixMismatch is returned INSTEAD of writing when any row fails to match the current
// matrix. Refusing is the whole point: the write is an in-place UPDATE with no prior-value column,
// so a wrong regrade is unrecoverable, and it feeds the scorecard the router reads.
var ErrRescoreMatrixMismatch = errors.New("rescore refused: persisted prompts do not match the current exercise matrix")

// maxUnmatchedPromptSamples bounds the diagnostic sample.
const maxUnmatchedPromptSamples = 10

// RescoreExerciseResults recomputes persisted exercise quality/pass values
// using the current benchmark rubric.
func RescoreExerciseResults(ctx context.Context, store *db.Store, req RescoreRequest) (RescoreResult, error) {
	runID := strings.TrimSpace(req.RunID)
	rows := db.ListExerciseResultsForRescore(ctx, store, req.Models, runID)
	if rows == nil {
		rows = []db.ExerciseResultRow{}
	}

	result := RescoreResult{
		TotalRows:      len(rows),
		DryRun:         req.DryRun,
		ScoringRegime:  "prompt_contract_v1",
		FilteredModels: req.Models,
		FilteredRunID:  runID,
	}

	// FIRST PASS: establish whether every row can be graded under the regime this rescore claims.
	// This runs before any write, because the write is destructive and in place. A row that misses
	// the matrix gets a zero scoring contract, skips the coding oracle, and is scored by the retired
	// lexicons -- so writing it back would replace a measurement with a worse one while stamping it
	// prompt_contract_v1.
	for _, row := range rows {
		intent, err := llm.ParseIntentClassStrict(row.IntentClass)
		if err != nil {
			continue
		}
		complexity, err := llm.ParseComplexityLevel(row.Complexity)
		if err != nil {
			continue
		}
		if _, matched := llm.ResolveExercisePromptMatched(row.Prompt, intent, complexity); !matched {
			result.MatrixMisses++
			if len(result.UnmatchedPrompts) < maxUnmatchedPromptSamples {
				result.UnmatchedPrompts = append(result.UnmatchedPrompts, row.Prompt)
			}
		}
	}
	if result.MatrixMisses > 0 {
		// The regime label must describe what would actually be applied, not what was intended.
		result.ScoringRegime = "mixed_unmatched_rows_present"
		if !req.DryRun {
			return result, fmt.Errorf("%w: %d of %d rows unmatched; re-run with --dry-run to inspect, "+
				"or reconcile the matrix prompt literals with the persisted rows before rescoring",
				ErrRescoreMatrixMismatch, result.MatrixMisses, result.TotalRows)
		}
	}

	for _, row := range rows {
		intent, err := llm.ParseIntentClassStrict(row.IntentClass)
		if err != nil {
			continue
		}
		complexity, err := llm.ParseComplexityLevel(row.Complexity)
		if err != nil {
			continue
		}
		prompt, matched := llm.ResolveExercisePromptMatched(row.Prompt, intent, complexity)
		if !matched {
			// Counted in the first pass. Never scored: a zero contract would route it to the
			// retired lexicons, and reporting that number as a rescore is the defect itself.
			continue
		}
		newClass := NormalizeExerciseResultClass(row)
		newQuality := 0.0
		newPassed := false
		var newReasons []string
		var newFault string
		if ExerciseResultClassCountsAsEfficacy(newClass) {
			// Rescore with the SAME evidence the live path grades on. It used to call
			// ScoreExerciseResponse, which passes an EMPTY ResponseEvidence -- no tool ledger, no
			// written artifact -- so every rescored row was graded on strictly weaker evidence than
			// it was originally, and the result was written back to the store the router reads.
			// That produced errors in both directions: a model that called no tools scored a PASS
			// because the keyword backstop matches ordinary prose ("there are", "found"), while a
			// model that used tools correctly, or delivered code as a written file, was demoted to
			// quality_gate_failure for lacking evidence the rescore simply never loaded. Nothing was
			// missing to do this properly -- row.TurnID is on the row and the ledger reader lives in
			// this package; it was just not wired.
			ev := TurnToolEvidenceFromStore(ctx, store, row.TurnID)
			if ev.LedgerReaped {
				// Retention deleted the turn this row was graded on. Its grade was made with the
				// evidence present; a regrade now would rest on less, and could not be undone.
				result.EvidenceReaped++
				continue
			}
			// Reasons are captured, not discarded. A rescored row carrying a fresh number and
			// the old row's rationale would describe a grade it no longer holds.
			var codingEv *llm.CodingArtifactEvidence
			newQuality, codingEv, newReasons = llm.ScoreExerciseResponseWithReasons(prompt, row.Content, llm.ResponseEvidence{
				WrittenArtifact: ev.WrittenArtifact,
				ToolSucceeded:        ev.ToolSucceeded,
				SucceededTools:       ev.SucceededTools,
				RecallMemoryAllEmpty: ev.RecallMemoryAllEmpty,
				ToolOutput:           ev.ToolOutput,
				ToolAttempted:   ev.ToolAttempted,
				LedgerFault:     ev.LedgerFault,
				LedgerConsulted: ev.LedgerConsulted,
			})
			newFault = ev.LedgerFault
			newPassed = llm.ExerciseRowPassed(newQuality, codingEv) && row.ErrorMsg == ""
			if codingEv != nil && codingEv.ToolchainMissing {
				// The grader, not the model, is why there is no score. Classing this as a quality
				// failure would average a missing `go` binary into the scorecard and the priors.
				newClass = string(llm.ExerciseOutcomeCodingToolchainUnavailable)
				newPassed = row.Passed
				newQuality = row.Quality
			} else if row.ErrorMsg == "" && strings.TrimSpace(row.Content) != "" {
				if newPassed {
					newClass = string(llm.ExerciseOutcomeCleanPass)
				} else {
					newClass = string(llm.ExerciseOutcomeQualityGateFailure)
				}
			}
		}

		if newQuality != row.Quality {
			result.QualityChanged++
		}
		if newPassed != row.Passed {
			result.PassFlips++
		}
		if !req.DryRun && (newQuality != row.Quality || newPassed != row.Passed || newClass != row.ResultClass) {
			if err := db.UpdateExerciseResultScore(ctx, store, row.ID, newQuality, newPassed, newClass, newReasons, newFault); err != nil {
				return result, err
			}
			result.Updated++
		}

		if len(result.PreviewChanges) < 10 && (newQuality != row.Quality || newPassed != row.Passed || newClass != row.ResultClass) {
			result.PreviewChanges = append(result.PreviewChanges, RescorePreview{
				ID:         row.ID,
				RunID:      row.RunID,
				Model:      row.Model,
				Prompt:     row.Prompt,
				OldQuality: row.Quality,
				NewQuality: newQuality,
				OldPassed:  row.Passed,
				NewPassed:  newPassed,
				OldClass:   row.ResultClass,
				NewClass:   newClass,
			})
		}
	}

	return result, nil
}

func NormalizeExerciseResultClass(row db.ExerciseResultRow) string {
	class := strings.TrimSpace(row.ResultClass)
	if class != "" {
		return class
	}
	if llm.ExerciseContentIsFrameworkWithheld(row.Content) {
		return string(llm.ExerciseOutcomeResponseRejected)
	}
	if strings.TrimSpace(row.ErrorMsg) != "" {
		return classifyLegacyExerciseError(row.ErrorMsg)
	}
	if legacyBlankZeroFailure(row) {
		return string(llm.ExerciseOutcomeValidityAmbiguous)
	}
	if strings.TrimSpace(row.Content) == "" {
		return string(llm.ExerciseOutcomeEmptyResponse)
	}
	if row.Passed {
		return string(llm.ExerciseOutcomeCleanPass)
	}
	return string(llm.ExerciseOutcomeQualityGateFailure)
}

// ExerciseResultClassCountsAsEfficacy delegates to the single source of truth in
// package llm, so the live and rescore paths can never disagree on which classes are
// efficacy evidence. The prior hand-maintained copy here had drifted — it omitted
// auth/credit/circuit, so those failures wrongly counted as efficacy on the rescore
// path (grader defect #6 tail). An unknown class string hits llm's default (counts),
// preserving prior semantics for anything unrecognized.
func ExerciseResultClassCountsAsEfficacy(class string) bool {
	return llm.ExerciseOutcomeCountsAsEfficacyEvidence(llm.ExerciseOutcomeClass(strings.TrimSpace(class)))
}

func classifyLegacyExerciseError(errorMsg string) string {
	msg := strings.ToLower(strings.TrimSpace(errorMsg))
	switch {
	case msg == "":
		return string(llm.ExerciseOutcomeTransportError)
	// Framework-driving / precise provider causes FIRST, mirroring the live
	// classifyExerciseFailure order (grader defect #6): each must beat a broader
	// case below — model-not-found before the "model not found"->ModelUnavailable
	// case (a 404's "resource_not_found" is a wrong id, not an unavailable model),
	// and max-turns before the timeout case (loop exhaustion is not a timeout).
	case strings.Contains(msg, "resource_not_found") ||
		strings.Contains(msg, "model_not_found") ||
		strings.Contains(msg, "not found the model") ||
		(strings.Contains(msg, "does not exist") && strings.Contains(msg, "model")):
		return string(llm.ExerciseOutcomeModelNotFound)
	case strings.Contains(msg, "ignored tool_choice"):
		return string(llm.ExerciseOutcomeForcedToolChoiceUnsupported)
	case strings.Contains(msg, "empty choices"):
		return string(llm.ExerciseOutcomeParseEmptyChoices)
	case strings.Contains(msg, "max turns exceeded") || strings.Contains(msg, "max turns"):
		return string(llm.ExerciseOutcomeMaxTurnsExceeded)
	case strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "client.timeout") ||
		strings.Contains(msg, "awaiting headers"):
		return string(llm.ExerciseOutcomeProviderTimeout)
	case strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "provider unreachable") ||
		strings.Contains(msg, "provider not reachable") ||
		strings.Contains(msg, "ollama is not running"):
		return string(llm.ExerciseOutcomeProviderUnreachable)
	case strings.Contains(msg, "model not found") ||
		strings.Contains(msg, "model unavailable") ||
		strings.Contains(msg, "model is unavailable") ||
		strings.Contains(msg, "not installed") ||
		strings.Contains(msg, "pull model") ||
		strings.Contains(msg, "pull the model"):
		return string(llm.ExerciseOutcomeModelUnavailable)
	case strings.Contains(msg, "credit exhausted") ||
		strings.Contains(msg, "credits exhausted") ||
		strings.Contains(msg, "insufficient balance") ||
		strings.Contains(msg, "insufficient_quota") ||
		strings.Contains(msg, "exceeded_current_quota") ||
		strings.Contains(msg, "exceeded quota") ||
		strings.Contains(msg, "current quota") ||
		strings.Contains(msg, "no tokens left") ||
		strings.Contains(msg, "account_suspended"):
		return string(llm.ExerciseOutcomeCreditExhausted)
	case strings.Contains(msg, "no providers available") ||
		strings.Contains(msg, "no provider available") ||
		strings.Contains(msg, "no eligible provider") ||
		strings.Contains(msg, "no eligible model") ||
		strings.Contains(msg, "circuit breaker open"):
		return string(llm.ExerciseOutcomeProviderSelection)
	case llm.ProviderContractErrorSignature(msg):
		return string(llm.ExerciseOutcomeInvalidRequest)
	case strings.Contains(msg, "runner") ||
		strings.Contains(msg, "process exited") ||
		strings.Contains(msg, "signal: killed") ||
		strings.Contains(msg, "out of memory") ||
		strings.Contains(msg, "oom") ||
		strings.Contains(msg, "panic"):
		return string(llm.ExerciseOutcomeRunnerFailure)
	case strings.Contains(msg, "500") ||
		strings.Contains(msg, "502") ||
		strings.Contains(msg, "503") ||
		strings.Contains(msg, "504") ||
		strings.Contains(msg, "internal error") ||
		strings.Contains(msg, "server error"):
		return string(llm.ExerciseOutcomeProviderServerError)
	default:
		return string(llm.ExerciseOutcomeTransportError)
	}
}

func legacyBlankZeroFailure(row db.ExerciseResultRow) bool {
	return strings.TrimSpace(row.ResultClass) == "" &&
		strings.TrimSpace(row.ErrorMsg) == "" &&
		strings.TrimSpace(row.Content) == "" &&
		!row.Passed &&
		row.Quality == 0
}
