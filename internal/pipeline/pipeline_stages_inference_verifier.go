// Code organization: part of package pipeline, split from pipeline_stages_inference_helpers.go (~500-line cap).
package pipeline

import (
	"context"
	"fmt"
	"strings"

	"kopos/internal/core"
	"kopos/internal/llm"

	"github.com/rs/zerolog/log"
)

// runVerifierPass performs the lightweight verifier pass and its single
// bounded retry, including evidence recovery and guard re-application. It
// returns done=true with an outcome/err when it finalizes or fails the turn;
// otherwise it returns the (possibly mutated) result/finalGuardResult/turns for
// the caller to finalize. Extracted verbatim from runStandardInferenceWithTrace
// (~120-line function cap).
func (p *Pipeline) runVerifierPass(ctx context.Context, cfg Config, session *Session, policy TurnEnvelopePolicy, result string, msgID, turnID string, turns int, guardRetried, guardExhaustedBlocked bool, finalGuardResult ApplyResult, activeGuards *GuardChain, tr *TraceRecorder, dr *TurnDiagnosticsRecorder) (string, ApplyResult, int, *Outcome, error, bool) {
	// Lightweight verifier pass: if the answer ignores clear evidence gaps,
	// contradictions, or multi-part coverage, request one revision before we
	// persist the assistant message.
	verifyCtx, verifyResult, verifySummary := p.verifyAssistantResult(session, result, tr)
	verifyRetryDisposition := decideVerifierRetryAfterProgress(verifyResult, verifyCtx, executionProgressFromGuardContext(p.buildGuardContext(session)))
	if !verifyResult.Passed && guardExhaustedBlocked {
		verifyRetryDisposition = RetryDisposition{
			Allow:        false,
			Reason:       "turn already reached a truthful hard-contract blocker after bounded guard retries",
			OperatorNote: "the turn stopped at a blocker it reported truthfully, so this concern was recorded rather than retried",
		}
	}
	if !verifyResult.Passed && finalGuardResult.GroundingForgiven {
		// Forgiveness is TERMINAL. The forgive-only grounding judge already accepted this
		// answer as honest grounded content and cleared the GUARD retry at the forgiveness
		// source (guard_retry.go); the verifier pass (e.g. subgoal_coverage) must not then
		// re-run the model over a forgiven answer and risk exhausting to a canned "held this
		// back" non-answer (the answer-fidelity north-star: no recovery discards a correct
		// answer). The verifier finding is still recorded as RCA evidence below.
		verifyRetryDisposition = RetryDisposition{
			Allow:  false,
			Reason: "grounding judge forgave the answer as honest grounded content; forgiveness is terminal over the verifier retry",
			// The judge ADJUDICATED the doubt away rather than deferring on it, so the answer is
			// delivered unmarked. Marking an answer a grounding check just accepted would contradict
			// that check in front of the operator.
			ConcernAdjudicated: true,
		}
	}
	if !verifyResult.Passed && reflectPhaseSuppressesVerifierRetry(session.LastAssistantPhase(), verifyResult) {
		verifyRetryDisposition = RetryDisposition{
			Allow:        false,
			Reason:       "turn already completed reflective finalization after successful execution; generic verifier retry would violate the R-TEOR-R boundary",
			OperatorNote: "the turn had already finished its work and written up the result, so this concern was recorded rather than retried",
		}
	}
	if !verifyResult.Passed && verifyRetryDisposition.Allow && p.executedRouteIsSlowLocal(dr) {
		// Slow local route: a verifier re-run re-runs the model on a single-slot
		// CPU-bound host, serializing behind one slot and compounding the F28 wedge.
		// Deliver the shaped answer and record the finding as RCA evidence instead of
		// re-running — all-in-on-shaping (the verifier concern is logged, not silently
		// dropped, at line 50 below).
		//
		// Keyed on the EXECUTED route, never the configured primary. Asking
		// inferenceRouteIsLocal(ctx) answers "is the configured primary local", which is a
		// different question: the router routinely selects a cloud model while the primary
		// stays local (turn 054fe3b7, 3/3 attempts on deepseek at 1673ms, 0 fallback events,
		// primary bundled-llama.cpp/Qwen2.5-3B). That turn suppressed a CORRECT verifier
		// finding (subgoal_coverage: "covers 1/2 requested parts") on a wedge rationale that
		// could not apply, and delivered fabricated tool-call prose as the final answer.
		verifyRetryDisposition = RetryDisposition{
			Allow:        false,
			Reason:       "slow local route: verifier re-run would re-run the model on a single-slot CPU-bound host (F28 wedge); delivered the shaped answer and recorded the finding",
			OperatorNote: "a retry would have re-run a slow local model and stalled the turn, so this concern was recorded rather than retried",
		}
	}
	verifierRecoveredFromEvidence := false
	if !verifyResult.Passed && verifyRetryDisposition.Allow {
		var recErr error
		var recDone bool
		result, finalGuardResult, verifierRecoveredFromEvidence, verifyRetryDisposition, recErr, recDone =
			p.recoverVerifierFromEvidence(ctx, session, result, finalGuardResult, verifyResult, verifySummary, verifyRetryDisposition, activeGuards, dr)
		if recDone {
			return result, finalGuardResult, turns, nil, recErr, true
		}
	}
	if !verifyResult.Passed && !verifyRetryDisposition.Allow && dr != nil && !verifierRecoveredFromEvidence {
		dr.RecordEvent("verifier_contract_evaluated", "warning",
			"verifier contract finding recorded without retry",
			"The answer had verifier concerns, but the retry policy preserved the best available task-specific response and recorded the finding as RCA evidence.",
			map[string]any{
				"issues":             verifyResult.RetryMessage(),
				"issue_codes":        verifySummary.IssueCodes,
				"suppression_reason": verifyRetryDisposition.Reason,
				"contract_events":    verifierContractEventDetails(verifyResult, verifyRetryDisposition),
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	// Per-turn retry cost ceiling (Rule 7): if this turn has already spent its
	// retry token budget on earlier repair attempts, refuse the verifier retry and
	// preserve the best-available answer rather than spending another paid model
	// call. Fail closed by flipping the disposition so the existing suppression
	// path owns the rest; the breach is surfaced as its own diagnostic event.
	if !verifyResult.Passed && verifyRetryDisposition.Allow && retryTokenCeilingBreached(dr) {
		recordRetryTokenCeilingBreach(dr, "verifier")
		p.storeTurnDiagnostics(ctx, dr)
		verifyRetryDisposition = RetryDisposition{
			Allow:        false,
			Reason:       "per-turn retry token ceiling reached; preserved best-available answer instead of spending more on paid retries",
			OperatorNote: "this turn had spent its retry budget, so this concern was recorded rather than retried",
		}
	}
	// ONE OWNER of the operator-visible marking. Every suppression above converges here, and this
	// is the last point at which the delivered answer can still be changed, so the marking is
	// applied once for all of them rather than at each source -- which is how four suppression
	// paths came to record their findings correctly and show the operator nothing.
	//
	// Skipped when the doubt was ADJUDICATED rather than deferred (ConcernAdjudicated: a grounding
	// check accepted the answer, or the finding was repaired from typed evidence). There is no
	// residual doubt to disclose there, and marking a settled answer would train the operator to
	// ignore the marker.
	if !verifyResult.Passed && !verifyRetryDisposition.Allow && !verifierRecoveredFromEvidence {
		literal := replyOnlyLiteralCased(p.buildGuardContext(session).UserPrompt)
		if dr != nil && !verifyRetryDisposition.ConcernAdjudicated && literalContractSettlesConcern(result, literal, verifyResult) {
			dr.RecordEvent("verifier_concern_settled_by_literal_contract", "ok",
				"narrative-only verifier finding settled by the reply-only literal contract",
				"The user asked for only a literal, and the answer is exactly that literal. The verifier's remaining findings are about how the answer reads, which the user already fixed, so no note was added.",
				map[string]any{
					"literal":     literal,
					"issue_codes": verifySummary.IssueCodes,
					"issues":      verifyResult.RetryMessage(),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = markSuppressedVerifierConcern(result, literal, verifyResult, verifyRetryDisposition)
	}

	if !verifyResult.Passed && verifyRetryDisposition.Allow {
		return p.executeVerifierRetry(ctx, cfg, session, policy, result, msgID, turnID, turns, guardRetried, finalGuardResult, verifyCtx, verifyResult, verifySummary, verifyRetryDisposition, activeGuards, tr, dr)
	} else if !verifyResult.Passed && dr != nil && !verifierRecoveredFromEvidence {
		progress := executionProgressFromGuardContext(p.buildGuardContext(session))
		dr.RecordEvent("verifier_retry_suppressed", "ok",
			"verifier retry suppressed after substantive execution progress",
			"The answer already completed real tool-backed work, so the remaining verifier findings were recorded as concerns instead of triggering another model attempt.",
			map[string]any{
				"issues":             verifyResult.RetryMessage(),
				"issue_codes":        verifySummary.IssueCodes,
				"suppression_reason": verifyRetryDisposition.Reason,
				"successful_tools":   progress.SuccessfulToolResults,
				"artifact_writes":    progress.SuccessfulArtifactWrites,
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}

	return result, finalGuardResult, turns, nil, nil, false
}

// retryMadeNoVerifierProgress reports whether a still-failing verifier retry left
// every original issue code unresolved (original issues ⊆ retry issues). Such a retry
// did not fix what it was asked to fix, so finalizing it over the original is pure
// churn that can DROP load-bearing content the original carried. v1.4.1 RCA: a
// subgoal_coverage retry re-rolled a correct "9300" into "930" — both attempts flagged
// subgoal_coverage, so the retry made no progress yet replaced the correct original.
// A fidelity-motivated retry must never reduce fidelity: preserve the original when
// the retry resolved none of the original issues.
func retryMadeNoVerifierProgress(originalIssues, retryIssues []string) bool {
	if len(originalIssues) == 0 {
		return false
	}
	retry := make(map[string]bool, len(retryIssues))
	for _, c := range retryIssues {
		retry[c] = true
	}
	for _, c := range originalIssues {
		if !retry[c] {
			return false // an original issue is gone -> the retry resolved something
		}
	}
	return true // every original issue still present -> no progress
}

// executeVerifierRetry runs the single bounded verifier-requested re-inference,
// re-applies the guard chain to the retry output (recovering or fail-closing on
// exhaustion), and re-verifies the revised answer. Returns done=true only when
// it finalizes or fails the turn; the fall-through done=false path carries the
// chosen result/finalGuardResult/turns back to runVerifierPass. Extracted
// verbatim from runVerifierPass (~120-line function cap).
func (p *Pipeline) executeVerifierRetry(ctx context.Context, cfg Config, session *Session, policy TurnEnvelopePolicy, result, msgID, turnID string, turns int, guardRetried bool, finalGuardResult ApplyResult, verifyCtx VerificationContext, verifyResult VerificationResult, verifySummary VerifierSummary, verifyRetryDisposition RetryDisposition, activeGuards *GuardChain, tr *TraceRecorder, dr *TurnDiagnosticsRecorder) (string, ApplyResult, int, *Outcome, error, bool) {
	retryPlan := buildVerifierRetryPlan(verifyResult, verifyCtx, session.SelectedToolDefs())
	policy = p.maybeExpandTurnEnvelope(ctx, session, policy, verifyResult, dr)
	if len(retryPlan.ToolDefs) > 0 && len(retryPlan.ToolDefs) != len(session.SelectedToolDefs()) {
		session.SetSelectedToolDefs(retryPlan.ToolDefs)
	}
	if dr != nil {
		dr.IncrementSummaryCounter("verifier_retry_count", 1)
		dr.RecordEvent("verifier_retry_scheduled", "error",
			"verifier requested a retry",
			"The first answer did not meet verification requirements, so the system tried again.",
			map[string]any{
				"issues":            verifyResult.RetryMessage(),
				"issue_codes":       verifySummary.IssueCodes,
				"turn_weight":       string(policy.Weight),
				"contested_claims":  verifySummary.ContestedCount,
				"proof_gap_claims":  verifySummary.ProofGapCount,
				"reconciled_claims": verifySummary.ReconciledCount,
				"correction_plan":   formatVerifierRetryCorrectionSummary(retryPlan),
				"contract_events":   verifierContractEventDetails(verifyResult, verifyRetryDisposition),
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	log.Debug().
		Str("session", session.ID).
		Str("issues", verifyResult.RetryMessage()).
		Msg("verifier requested retry")
	session.AddSystemMessage(anchorVerifierRetryToCurrentRequest(verifyCtx.UserPrompt, retryPlan.Message))
	retryContent, retryTurns, retryErr := p.executor.RunLoop(ctx, session)
	if retryErr != nil {
		// Fail loud, not a debug-swallow: this retry error frequently carries a
		// framework defect (an invalid_request the framework itself built, or a
		// routing miss) that must be visible, not buried at debug. Preserve the
		// pre-retry answer below (canned prose is worse), but surface the cause at
		// warn and distinguish a framework contract error from a real provider fault.
		if llm.ProviderContractErrorSignature(retryErr.Error()) {
			log.Warn().Err(retryErr).Str("session", session.ID).Msg("verifier retry failed on a FRAMEWORK contract error (a malformed request the framework built); preserving the pre-retry answer; fix the request shape, do not blame the model or provider")
		} else {
			log.Warn().Err(retryErr).Str("session", session.ID).Msg("verifier retry inference failed (provider/runtime error): preserving the pre-retry answer")
		}
		if dr != nil {
			dr.RecordEvent("verifier_retry_failed", "error",
				"verifier retry failed before a valid final answer was produced",
				"The system attempted a verifier-requested rewrite, but the retry itself failed, so the best available task-specific response was preserved and the verification failure stayed in diagnostics.",
				map[string]any{
					"issues":      verifyResult.RetryMessage(),
					"issue_codes": verifySummary.IssueCodes,
					"reason":      retryErr.Error(),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		// Preserve the original task-specific answer instead of replacing it
		// with framework-authored canned failure prose.
		session.AddAssistantMessage(result, nil)
		return result, finalGuardResult, turns, nil, nil, false
	}
	turns += retryTurns
	if activeGuards != nil {
		guardCtx := p.buildGuardContext(session)
		finalGuardResult = activeGuards.ApplyFullWithContext(retryContent, guardCtx)
		retryContent = finalGuardResult.Content
		if finalGuardResult.Blocked {
			return result, finalGuardResult, turns, nil, core.WrapError(core.ErrPolicy, "verifier retry blocked by guard", fmt.Errorf("%s", finalGuardResult.BlockReason)), true
		}
		if finalGuardResult.RetryRequested && guardExhaustionMustFailClosed(finalGuardResult.Violations) {
			result, o, e := p.handleVerifierRetryGuardExhaustion(ctx, cfg, session, result, msgID, turnID, turns, guardRetried, finalGuardResult, guardCtx, tr, dr)
			return result, finalGuardResult, turns, o, e, true
		}
	}
	if strings.TrimSpace(retryContent) == "" && strings.TrimSpace(result) != "" {
		if dr != nil {
			dr.RecordEvent("verifier_retry_empty_preserved_original", "warning",
				"empty verifier retry ignored",
				"The verifier-requested retry produced no content. The pipeline preserved the prior non-empty task answer instead of finalizing an empty user-visible response.",
				map[string]any{
					"initial_issues":      verifyResult.RetryMessage(),
					"initial_issue_codes": verifySummary.IssueCodes,
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		return result, finalGuardResult, turns, nil, nil, false
	}
	_, retryVerifyResult, retryVerifySummary := p.verifyAssistantResult(session, retryContent, tr)
	if !retryVerifyResult.Passed {
		// Preservation guarantee (v1.4.1 fidelity RCA): a retry that fixed none of the
		// original issues AND is strictly shorter than the original made no progress
		// while dropping content — replacing the original with it is a fidelity loss
		// (9300 -> 930, both flagged subgoal_coverage). Keep the original in that case,
		// mirroring the empty-retry preservation above. The strict-shorter qualifier
		// preserves the deliberate artifact-correction behavior: a retry that grows or
		// rewrites the answer (an overclaim correction) is longer-or-equal and is taken.
		origTrimmed := strings.TrimSpace(result)
		if origTrimmed != "" &&
			retryMadeNoVerifierProgress(verifySummary.IssueCodes, retryVerifySummary.IssueCodes) &&
			len(strings.TrimSpace(retryContent)) < len(origTrimmed) {
			if dr != nil {
				dr.RecordEvent("verifier_retry_no_progress_preserved_original", "warning",
					"verifier retry made no progress; preserved the original answer",
					"The verifier-requested retry still failed verification with the same unresolved concerns, so the pipeline kept the original task answer rather than finalize a re-rolled answer that could have dropped correct content.",
					map[string]any{
						"initial_issue_codes": verifySummary.IssueCodes,
						"retry_issue_codes":   retryVerifySummary.IssueCodes,
						"original_head":       diagSnippet(result, 200),
						"retry_head":          diagSnippet(retryContent, 200),
					},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
			return result, finalGuardResult, turns, nil, nil, false
		}
		if dr != nil {
			dr.RecordEvent("verifier_retry_rechecked", "error",
				"verifier retry still failed final verification",
				"The revised answer was checked again before finalization and still did not satisfy verification requirements, so the revised task-specific answer was preserved and the remaining verification concerns stayed in diagnostics.",
				map[string]any{
					"issues":      retryVerifyResult.RetryMessage(),
					"issue_codes": retryVerifySummary.IssueCodes,
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = retryContent
		session.AddAssistantMessage(result, nil)
		return result, finalGuardResult, turns, nil, nil, false
	}
	if dr != nil {
		dr.RecordEvent("verifier_retry_rechecked", "ok",
			"verifier retry passed final verification",
			"The revised answer was re-verified before finalization and satisfied the verification requirements.",
			map[string]any{
				"issue_codes": retryVerifySummary.IssueCodes,
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	result = retryContent
	return result, finalGuardResult, turns, nil, nil, false
}

// recoverVerifierFromEvidence attempts to satisfy or fail-close a verifier
// finding deterministically from typed runtime evidence, re-applying the guard
// chain. Returns done=true with a non-nil err only on a terminal guard block.
// On success it reports recovered=true and a non-retry disposition. Extracted
// verbatim from runVerifierPass (~120-line function cap).
func (p *Pipeline) recoverVerifierFromEvidence(ctx context.Context, session *Session, result string, finalGuardResult ApplyResult, verifyResult VerificationResult, verifySummary VerifierSummary, verifyRetryDisposition RetryDisposition, activeGuards *GuardChain, dr *TurnDiagnosticsRecorder) (string, ApplyResult, bool, RetryDisposition, error, bool) {
	guardCtx := p.buildGuardContext(session)
	recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(verifyResult, guardCtx, result)
	if !ok {
		// RCA (Rule 14): when evidence recovery declines, record WHAT it had to
		// work with. The ADV-VAULT-EVIDENCE-DELIVERY canned-exhaustion turned out
		// to be the recovery finding zero usable filesystem evidence at recovery
		// time even though list_directory ran — invisible to the post-turn
		// snapshot. This trail makes "why didn't the grounded answer get
		// delivered?" answerable from recorded state instead of inference.
		if dr != nil {
			fsTools, names := 0, make([]string, 0, len(guardCtx.ToolResults))
			for _, tr := range guardCtx.ToolResults {
				n := strings.ToLower(strings.TrimSpace(tr.ToolName))
				names = append(names, n)
				if (n == "list_directory" || n == "read_file") && !toolResultSignalsFailure(tr) {
					fsTools++
				}
			}
			// Session role sequence + the last-user boundary: pins WHETHER any
			// role="tool" evidence reached the session the recovery reads, and where
			// currentTurnToolResults starts scanning.
			msgs := session.Messages()
			roles := make([]string, 0, len(msgs))
			lastUser, toolMsgs := -1, 0
			for i, m := range msgs {
				roles = append(roles, m.Role)
				if m.Role == "user" {
					lastUser = i
				}
				if m.Role == "tool" {
					toolMsgs++
				}
			}
			dr.RecordEvent("verifier_evidence_recovery_declined", "warning",
				"verifier evidence recovery found no projectable typed evidence",
				"The verifier flagged a coverage/proof gap, but the runtime had no usable typed evidence to project a grounded answer from, so the turn continued toward retry/terminal handling.",
				map[string]any{
					"issue_codes":            verifySummary.IssueCodes,
					"tool_result_count":      len(guardCtx.ToolResults),
					"fs_inspection_evidence": fsTools,
					"tool_names":             names,
					"session_roles":          roles,
					"session_tool_msgs":      toolMsgs,
					"last_user_index":        lastUser,
					"session_msg_count":      len(msgs),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		return result, finalGuardResult, false, verifyRetryDisposition, nil, false
	}
	result = recovered
	verifyRetryDisposition = RetryDisposition{
		Allow:  false,
		Reason: "verifier finding resolved deterministically from typed runtime evidence",
		// Repaired, not deferred: there is no residual doubt to disclose.
		ConcernAdjudicated: true,
	}
	if activeGuards != nil {
		finalGuardResult = activeGuards.ApplyFullWithContext(result, guardCtx)
		result = finalGuardResult.Content
		if finalGuardResult.Blocked {
			return result, finalGuardResult, true, verifyRetryDisposition, core.WrapError(core.ErrPolicy, "verifier evidence recovery blocked by guard", fmt.Errorf("%s", finalGuardResult.BlockReason)), true
		}
		if finalGuardResult.RetryRequested && guardExhaustionMustFailClosed(finalGuardResult.Violations) {
			// A specific honest blocker (read-only tools, unconfirmed write, named
			// output-shape) is surfaced; otherwise DELIVER the model's content rather
			// than a canned non-answer (F25, operator: no canned messages). result is
			// already the model's content, so fall through to the success return.
			if blocked, ok := blockedOutcomeForGuardExhaustion(finalGuardResult, guardCtx); ok {
				result = blocked
			}
		}
	}
	if dr != nil {
		dr.RecordEvent("verifier_retry_recovered_from_evidence", "ok",
			"verifier retry replaced by typed evidence recovery",
			"The verifier identified a proof gap, but the runtime already had typed evidence that could deterministically satisfy or fail-close the obligation, so the pipeline avoided another model repair attempt.",
			map[string]any{
				"issues":        verifyResult.RetryMessage(),
				"issue_codes":   verifySummary.IssueCodes,
				"reason":        verifyRetryDisposition.Reason,
				"selected_head": diagSnippet(result, 200),
				"selected_len":  len(result),
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	return result, finalGuardResult, true, verifyRetryDisposition, nil, false
}

// handleVerifierRetryGuardExhaustion fail-closes a verifier retry that still
// violated a hard guard contract: it recovers from typed evidence, records a
// blocked outcome, or returns a terminal error. It always terminates the turn,
// returning the chosen result plus the finalized outcome/err. Extracted
// verbatim from executeVerifierRetry (~120-line function cap).
func (p *Pipeline) handleVerifierRetryGuardExhaustion(ctx context.Context, cfg Config, session *Session, result, msgID, turnID string, turns int, guardRetried bool, finalGuardResult ApplyResult, guardCtx *GuardContext, tr *TraceRecorder, dr *TurnDiagnosticsRecorder) (string, *Outcome, error) {
	previous := result
	// Decline a recovery that is raw machine noise — ship the honest blocker
	// instead of a degenerate answer over the withheld one (audit Group C).
	content, kind := deliverGuardExhaustionOutcome(finalGuardResult, guardCtx)
	if kind == guardExhaustionRecovered {
		recovered := content
		result = recovered
		if dr != nil {
			dr.RecordEvent("verifier_retry_guard_recovered_outcome", "ok",
				"verifier retry guard exhaustion recovered from typed evidence",
				"The verifier-requested retry still violated a hard guard contract, but the runtime had concrete typed evidence and emitted a grounded recovery answer instead of a generic terminal failure.",
				map[string]any{
					"violations":         finalGuardResult.Violations,
					"retry_reason":       finalGuardResult.RetryReason,
					"recovered_head":     diagSnippet(recovered, 200),
					"recovered_len":      len(recovered),
					"previous_head":      diagSnippet(previous, 200),
					"selection_diverged": strings.TrimSpace(recovered) != strings.TrimSpace(previous),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		o, e := p.finalizeStandardResponse(ctx, cfg, session, result, msgID, turnID, turns, guardRetried, finalGuardResult, true, tr, dr)
		return result, o, e
	}
	if kind == guardExhaustionBlocked {
		blocked := content
		result = blocked
		// RCA (Rule 14): the withhold was previously invisible in the INFO journal,
		// so a "we held this back" non-answer could not be traced to its check.
		// Record WHICH check withheld the answer and a head of WHAT was suppressed.
		log.Info().Strs("violations", finalGuardResult.Violations).Str("retry_reason", finalGuardResult.RetryReason).
			Int("withheld_len", len(previous)).Str("withheld_head", diagSnippet(previous, 200)).
			Msg("guard exhaustion: model content WITHHELD, replaced by a blocked outcome (verifier retry path)")
		if dr != nil {
			blockedSummary, blockedNarrative, blockedDetails := guardExhaustionBlockedDiagnostics(finalGuardResult, guardCtx)
			dr.RecordEvent("verifier_retry_guard_blocked_outcome", "error",
				blockedSummary,
				blockedNarrative,
				blockedDetails,
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		o, e := p.finalizeStandardResponse(ctx, cfg, session, result, msgID, turnID, turns, guardRetried, finalGuardResult, true, tr, dr)
		return result, o, e
	}
	// No specific honest blocker matched — DELIVER the model's content rather than a
	// canned non-answer (F25, operator: no canned messages). result is the model's
	// content here (recovery already returned early if it produced grounded output).
	log.Info().Strs("violations", finalGuardResult.Violations).Str("retry_reason", finalGuardResult.RetryReason).
		Int("delivered_len", len(result)).
		Msg("guard exhaustion: delivering model content instead of a canned substitution (F25)")
	o, e := p.finalizeStandardResponse(ctx, cfg, session, result, msgID, turnID, turns, guardRetried, finalGuardResult, false, tr, dr)
	return result, o, e
}
