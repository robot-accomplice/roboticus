package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// defaultTokenBudget is the target context window size in tokens for compaction.
const defaultTokenBudget = 8192

// runStandardInference executes the full ReAct loop via the ToolExecutor interface.
func (p *Pipeline) runStandardInference(ctx context.Context, cfg Config, session *Session, msgID, turnID string) (*Outcome, error) {
	return p.runStandardInferenceWithTrace(ctx, cfg, session, msgID, turnID, nil)
}

// runStandardInferenceWithTrace is the trace-aware variant of runStandardInference.
// When tr is non-nil, guard evaluation results are annotated to the trace.
func (p *Pipeline) runStandardInferenceWithTrace(ctx context.Context, cfg Config, session *Session, msgID, turnID string, tr *TraceRecorder) (*Outcome, error) {
	if p.executor == nil {
		return nil, core.NewError(core.ErrConfig, "no tool executor configured")
	}

	ctx = core.WithSessionID(ctx, session.ID)
	ctx = core.WithTurnID(ctx, turnID)
	ctx = core.WithChannelLabel(ctx, cfg.ChannelLabel)
	dr := concreteDiagnosticsRecorderFromContext(ctx)
	policy := turnEnvelopePolicyFromContext(ctx)

	// Request assembly owns compaction. The pipeline records pressure here, but
	// must not rewrite session history before the agent context builder can use
	// topic tags and current-session evidence for relevance-ranked selection.
	if dr != nil {
		msgCount := len(session.Messages())
		toolCount := len(session.SelectedToolDefs())
		approxTokens := approximateSessionTokens(session)
		pressure := classifyContextPressure(approxTokens, toolCount)
		dr.SetSummaryField("turn_id", turnID)
		dr.SetSummaryField("session_id", session.ID)
		dr.SetSummaryField("channel", cfg.ChannelLabel)
		dr.SetSummaryField("request_messages", msgCount)
		dr.SetSummaryField("request_tools", toolCount)
		dr.SetSummaryField("request_approx_tokens", approxTokens)
		dr.SetSummaryField("context_pressure", pressure)
		dr.SetSummaryField("user_narrative", "")
		dr.SetSummaryField("operator_narrative", "")
		dr.RecordEvent("context_pressure_assessed", "ok",
			"context pressure assessed before inference",
			"Checked request size and tool/context pressure before asking the model.",
			map[string]any{
				"messages":            msgCount,
				"tools":               toolCount,
				"approx_tokens":       approxTokens,
				"context_pressure":    pressure,
				"turn_weight":         string(policy.Weight),
				"turn_policy_reason":  policy.Reason,
				"task_intent":         session.TaskIntent(),
				"task_complexity":     session.TaskComplexity(),
				"task_planned_action": session.TaskPlannedAction(),
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
		ctx = llm.WithInferenceObserver(ctx, dr)
	}
	annotateSelectedToolSurfaceForRCA(tr, session)

	// Thread model override into context for the LLM service to read.
	if cfg.ModelOverride != "" {
		ctx = core.WithModelOverride(ctx, cfg.ModelOverride)
	}
	if cfg.NoEscalate {
		ctx = core.WithNoEscalate(ctx)
	}

	var result string
	var turns int

	finalGuardResult := ApplyResult{}
	guardRetried := false
	guardExhaustedBlocked := false
	activeGuards := p.guardsForPreset(cfg.GuardSet)

	// Guard chain with full context and retry support. The helper owns the live
	// guard-triggered retry path even when no guards are configured, so there is
	// one authoritative inference+guard implementation.
	{
		guardStart := time.Now()
		liveRetryPolicy := DefaultRetryPolicy()
		liveRetryPolicy.MaxRetries = 2
		liveRetryPolicy.ErrorOnExhaust = false
		guardRun, guardErr := retryWithGuardsDetailed(ctx, p.executor, session, activeGuards, liveRetryPolicy, func() *GuardContext {
			return p.buildGuardContext(session)
		}, decideGuardRetryAfterProgress, p.groundingJudgeForgiveFunc(dr))
		if guardErr != nil {
			if recovered, ok := recoveredOutcomeForTerminalInferenceError(p.buildGuardContext(session)); ok {
				result = recovered
				guardRun.Content = recovered
				turns = guardRun.Turns
				guardRetried = guardRun.GuardRetried
				finalGuardResult = ApplyResult{Content: recovered}
				if dr != nil {
					dr.RecordEvent("terminal_inference_error_recovered_outcome", "ok",
						"terminal model failure recovered from observed tool evidence",
						"The model failed after a successful tool-backed mutation. The pipeline emitted the observed mutation evidence instead of replacing completed work with generic failure prose.",
						map[string]any{
							"reason": guardErr.Error(),
						},
					)
					p.storeTurnDiagnostics(ctx, dr)
				}
			} else {
				if dr != nil && len(guardRun.FinalGuardResult.ContractEvents) > 0 {
					dr.RecordEvent("guard_contract_evaluated", guardContractEventStatus(guardRun.FinalGuardResult.ContractEvents),
						"guard contract violation blocked the response",
						"The response violated a hard guard contract and was blocked without substituting canned prose.",
						map[string]any{
							"violations":      guardRun.FinalGuardResult.Violations,
							"block_reason":    guardRun.FinalGuardResult.BlockReason,
							"contract_events": guardContractEventDetails(guardRun.FinalGuardResult.ContractEvents, "blocked"),
						},
					)
					p.storeTurnDiagnostics(ctx, dr)
				}
				return nil, core.WrapError(core.ErrLLM, "inference failed", guardErr)
			}
		} else {
			finalGuardResult = guardRun.FinalGuardResult
			result = guardRun.Content
			turns = guardRun.Turns
			guardRetried = guardRun.GuardRetried
		}
		guardResult := guardRun.InitialGuardResult
		if projected, ok := projectCountOnlyResultFromToolEvidence(result, p.buildGuardContext(session)); ok {
			result = projected
			guardRun.Content = projected
			if activeGuards != nil {
				finalGuardResult = activeGuards.ApplyFullWithContext(result, p.buildGuardContext(session))
				guardRun.FinalGuardResult = finalGuardResult
			}
			if dr != nil {
				dr.RecordEvent("response_projected_from_tool_evidence", "ok",
					"strict output contract satisfied from tool evidence",
					"The model returned a non-conforming count answer after current-turn inspection. The runtime emitted the bare aggregate from typed tool evidence instead of leaking raw tool output.",
					map[string]any{"content": result},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
		}
		if projected, ok := projectReplyOnlyLiteralResult(result, p.buildGuardContext(session)); ok {
			result = projected
			guardRun.Content = projected
			if activeGuards != nil {
				finalGuardResult = activeGuards.ApplyFullWithContext(result, p.buildGuardContext(session))
				guardRun.FinalGuardResult = finalGuardResult
			}
			if dr != nil {
				dr.RecordEvent("response_projected_from_contract", "ok",
					"reply-only literal contract satisfied deterministically",
					"The model returned an empty or over-shaped answer for a reply-only literal contract. The runtime emitted the requested literal.",
					map[string]any{"content": result},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
		}
		if projected, ok := projectInspectionListingResultFromToolEvidence(result, p.buildGuardContext(session)); ok {
			result = projected
			guardRun.Content = projected
			if activeGuards != nil {
				finalGuardResult = activeGuards.ApplyFullWithContext(result, p.buildGuardContext(session))
				guardRun.FinalGuardResult = finalGuardResult
			}
			if dr != nil {
				dr.RecordEvent("response_projected_from_tool_evidence", "ok",
					"inspection listing satisfied from tool evidence",
					"The model omitted concrete observed entries after current-turn inspection. The runtime emitted representative entries from typed tool evidence instead of preserving meta-prose.",
					map[string]any{"content": result},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
		}
		if projected, ok := projectSchedulerInventoryResultFromEvidence(result, p.buildGuardContext(session)); ok {
			result = projected
			guardRun.Content = projected
			if activeGuards != nil {
				finalGuardResult = activeGuards.ApplyFullWithContext(result, p.buildGuardContext(session))
				guardRun.FinalGuardResult = finalGuardResult
			}
			if dr != nil {
				dr.RecordEvent("response_projected_from_scheduler_evidence", "ok",
					"scheduler inventory answer satisfied from observed cron evidence",
					"The model deferred scheduler investigation after observed cron inventory was already available. The runtime emitted a bounded scheduler-inventory answer from central pipeline evidence instead of retrying into more model churn.",
					map[string]any{"content": result},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
		}
		if guardRetried && finalGuardResult.RetryRequested && guardExhaustionMustFailClosed(finalGuardResult.Violations) {
			guardCtx := p.buildGuardContext(session)
			if recovered, ok := recoveredOutcomeForGuardExhaustion(finalGuardResult, guardCtx); ok {
				result = recovered
				guardRun.Content = recovered
				if dr != nil {
					dr.RecordEvent("guard_exhaustion_recovered_outcome", "ok",
						"inspection/reporting answer recovered after bounded guard retries",
						"The model exhausted retries on the final reporting shape, but the runtime already had concrete inspection evidence and emitted a grounded recovery answer instead of surfacing an internal error.",
						map[string]any{
							"violations":       finalGuardResult.Violations,
							"retry_reason":     finalGuardResult.RetryReason,
							"inspection_roots": guardCtx.InspectionRoots,
						},
					)
					p.storeTurnDiagnostics(ctx, dr)
				}
			} else if blocked, ok := blockedOutcomeForGuardExhaustion(finalGuardResult, guardCtx); ok {
				result = blocked
				guardRun.Content = blocked
				guardExhaustedBlocked = true
				if dr != nil {
					// A guard-exhaustion-blocked turn is a diagnosable outcome, but
					// primary_diagnosis is otherwise derived only from retry counters
					// (guard/verifier/replay). The RCA turn 696abbc9 had guard_retry_count=0,
					// so it derived to an empty diagnosis. Set an explicit diagnosis here so
					// every blocked-exhaustion turn is greppable regardless of the counters.
					dr.SetSummaryField("primary_diagnosis", "guard_exhaustion_blocked")
					blockedSummary, blockedNarrative, blockedDetails := guardExhaustionBlockedDiagnostics(finalGuardResult, guardCtx)
					dr.RecordEvent("guard_exhaustion_blocked_outcome", "error",
						blockedSummary,
						blockedNarrative,
						blockedDetails,
					)
					p.storeTurnDiagnostics(ctx, dr)
				}
			} else {
				return nil, core.WrapError(core.ErrLLM, "inference failed",
					fmt.Errorf("%w: after bounded retries, last reason: %s", core.ErrGuardExhausted, finalGuardResult.RetryReason))
			}
		}
		if dr != nil && guardRetried {
			dr.IncrementSummaryCounter("guard_retry_count", 1)
			dr.RecordEvent("guard_retry_scheduled", "error",
				"guard chain requested a retry",
				"The first answer violated a guard, so the system tried again.",
				map[string]any{
					"violations":      guardRun.InitialGuardResult.Violations,
					"retry_reason":    guardRun.InitialGuardResult.RetryReason,
					"contract_events": guardContractEventDetails(guardRun.InitialGuardResult.ContractEvents, "scheduled"),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		if dr != nil && !guardRetried && len(guardRun.InitialGuardResult.ContractEvents) > 0 {
			dr.RecordEvent("guard_contract_evaluated", guardContractEventStatus(guardRun.InitialGuardResult.ContractEvents),
				"guard contract violation recorded without retry",
				"The response violated a guard contract; the finding was recorded as structured RCA evidence without scheduling a retry.",
				map[string]any{
					"violations":      guardRun.InitialGuardResult.Violations,
					"contract_events": guardContractEventDetails(guardRun.InitialGuardResult.ContractEvents, "recorded"),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		if dr != nil && guardRun.RetrySuppressed {
			progress := executionProgressFromGuardContext(p.buildGuardContext(session))
			dr.RecordEvent("guard_retry_suppressed", "ok",
				"guard retry suppressed after substantive execution progress",
				"The initial answer had already made real tool-backed progress, so the system recorded the guard concern without reusing the route again.",
				map[string]any{
					"violations":         guardRun.InitialGuardResult.Violations,
					"retry_reason":       guardRun.InitialGuardResult.RetryReason,
					"suppression_reason": guardRun.RetrySuppressReason,
					"successful_tools":   progress.SuccessfulToolResults,
					"artifact_writes":    progress.SuccessfulArtifactWrites,
					"contract_events":    guardContractEventDetails(guardRun.InitialGuardResult.ContractEvents, "suppressed"),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
			// Rule 14 triage telemetry: emit a dedicated event when the grounding
			// judge forgave a behavioral-guard rejection so forgiveness is
			// observable in logs and traces without parsing the suppression_reason.
			if strings.HasPrefix(guardRun.RetrySuppressReason, "grounding judge") {
				guardName := ""
				if len(guardRun.FinalGuardResult.Violations) > 0 {
					guardName = strings.TrimSpace(strings.SplitN(guardRun.FinalGuardResult.Violations[0], ":", 2)[0])
				}
				dr.RecordEvent("grounding_judge_forgave", "ok",
					"grounding judge forgave a behavioral-guard rejection",
					"The LLM grounding judge determined the response was honest grounded content and suppressed the guard retry.",
					map[string]any{
						"guard_name": guardName,
						"reason":     guardRun.RetrySuppressReason,
					},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
		}
		guardDur := time.Since(guardStart).Milliseconds()
		if activeGuards != nil {
			log.Debug().
				Str("session", session.ID).
				Bool("retry", guardResult.RetryRequested).
				Strs("violations", guardResult.Violations).
				Str("reason", guardResult.RetryReason).
				Msg("guard chain evaluated")
		}

		// Build per-guard trace entries for the dashboard.
		if tr != nil && activeGuards != nil {
			guardResults := make(map[string]GuardTraceEntry)
			for _, v := range guardResult.Violations {
				// Violations are in "name: reason" format from ApplyFull,
				// or just "name" from ApplyFullWithContext.
				parts := strings.SplitN(v, ":", 2)
				name := strings.TrimSpace(parts[0])
				reason := ""
				if len(parts) > 1 {
					reason = strings.TrimSpace(parts[1])
				}
				outcome := "fail"
				if guardResult.RetryRequested && name == guardResult.RetryReason {
					outcome = "retry"
				}
				guardResults[name] = GuardTraceEntry{Outcome: outcome, Reason: reason}
			}
			// Determine chain type based on guard set config.
			chainType := "full"
			if cfg.InferenceMode == InferenceStreaming {
				chainType = "stream"
			}
			AnnotateGuardTrace(tr, guardResults, chainType, guardDur)
		}
	}
	annotateSelectedToolSurfaceForRCA(tr, session)

	// Lightweight verifier pass: if the answer ignores clear evidence gaps,
	// contradictions, or multi-part coverage, request one revision before we
	// persist the assistant message.
	verifyCtx, verifyResult, verifySummary := p.verifyAssistantResult(session, result, tr)
	verifyRetryDisposition := decideVerifierRetryAfterProgress(verifyResult, verifyCtx, executionProgressFromGuardContext(p.buildGuardContext(session)))
	if !verifyResult.Passed && guardExhaustedBlocked {
		verifyRetryDisposition = RetryDisposition{
			Allow:  false,
			Reason: "turn already reached a truthful artifact-proof blocker after bounded guard retries",
		}
	}
	if !verifyResult.Passed && session.LastAssistantPhase() == "reflect" {
		verifyRetryDisposition = RetryDisposition{
			Allow:  false,
			Reason: "turn already completed reflective finalization after successful execution; generic verifier retry would violate the R-TEOR-R boundary",
		}
	}
	verifierRecoveredFromEvidence := false
	if !verifyResult.Passed && verifyRetryDisposition.Allow {
		guardCtx := p.buildGuardContext(session)
		if recovered, ok := recoveredOutcomeForVerifierFailure(verifyResult, guardCtx); ok {
			result = recovered
			verifierRecoveredFromEvidence = true
			verifyRetryDisposition = RetryDisposition{
				Allow:  false,
				Reason: "verifier finding resolved deterministically from typed runtime evidence",
			}
			if activeGuards != nil {
				finalGuardResult = activeGuards.ApplyFullWithContext(result, guardCtx)
				result = finalGuardResult.Content
				if finalGuardResult.Blocked {
					return nil, core.WrapError(core.ErrPolicy, "verifier evidence recovery blocked by guard", fmt.Errorf("%s", finalGuardResult.BlockReason))
				}
				if finalGuardResult.RetryRequested && guardExhaustionMustFailClosed(finalGuardResult.Violations) {
					if blocked, ok := blockedOutcomeForGuardExhaustion(finalGuardResult, guardCtx); ok {
						result = blocked
					} else {
						return nil, core.WrapError(core.ErrLLM, "inference failed",
							fmt.Errorf("%w: verifier evidence recovery violated hard guard contract: %s", core.ErrGuardExhausted, finalGuardResult.RetryReason))
					}
				}
			}
			if dr != nil {
				dr.RecordEvent("verifier_retry_recovered_from_evidence", "ok",
					"verifier retry replaced by typed evidence recovery",
					"The verifier identified a proof gap, but the runtime already had typed evidence that could deterministically satisfy or fail-close the obligation, so the pipeline avoided another model repair attempt.",
					map[string]any{
						"issues":      verifyResult.RetryMessage(),
						"issue_codes": verifySummary.IssueCodes,
						"reason":      verifyRetryDisposition.Reason,
					},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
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
	if !verifyResult.Passed && verifyRetryDisposition.Allow {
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
		session.AddSystemMessage(retryPlan.Message)
		retryContent, retryTurns, retryErr := p.executor.RunLoop(ctx, session)
		if retryErr != nil {
			log.Debug().Err(retryErr).Msg("verifier retry inference failed, using pre-verifier result")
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
		} else {
			turns += retryTurns
			if activeGuards != nil {
				guardCtx := p.buildGuardContext(session)
				finalGuardResult = activeGuards.ApplyFullWithContext(retryContent, guardCtx)
				retryContent = finalGuardResult.Content
				if finalGuardResult.Blocked {
					return nil, core.WrapError(core.ErrPolicy, "verifier retry blocked by guard", fmt.Errorf("%s", finalGuardResult.BlockReason))
				}
				if finalGuardResult.RetryRequested && guardExhaustionMustFailClosed(finalGuardResult.Violations) {
					if recovered, ok := recoveredOutcomeForGuardExhaustion(finalGuardResult, guardCtx); ok {
						result = recovered
						if dr != nil {
							dr.RecordEvent("verifier_retry_guard_recovered_outcome", "ok",
								"verifier retry guard exhaustion recovered from typed evidence",
								"The verifier-requested retry still violated a hard guard contract, but the runtime had concrete typed evidence and emitted a grounded recovery answer instead of a generic terminal failure.",
								map[string]any{
									"violations":   finalGuardResult.Violations,
									"retry_reason": finalGuardResult.RetryReason,
								},
							)
							p.storeTurnDiagnostics(ctx, dr)
						}
						goto finalizeResponse
					}
					if blocked, ok := blockedOutcomeForGuardExhaustion(finalGuardResult, guardCtx); ok {
						result = blocked
						if dr != nil {
							blockedSummary, blockedNarrative, blockedDetails := guardExhaustionBlockedDiagnostics(finalGuardResult, guardCtx)
							dr.RecordEvent("verifier_retry_guard_blocked_outcome", "error",
								blockedSummary,
								blockedNarrative,
								blockedDetails,
							)
							p.storeTurnDiagnostics(ctx, dr)
						}
						goto finalizeResponse
					}
					return nil, core.WrapError(core.ErrLLM, "inference failed",
						fmt.Errorf("%w: verifier retry violated hard guard contract: %s", core.ErrGuardExhausted, finalGuardResult.RetryReason))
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
			} else {
				_, retryVerifyResult, retryVerifySummary := p.verifyAssistantResult(session, retryContent, tr)
				if !retryVerifyResult.Passed {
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
				} else {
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
				}
			}
		}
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

	if strings.TrimSpace(result) == "" {
		if observed := synthesizePipelineResultFromToolObservations(session); observed != "" {
			result = observed
			if dr != nil {
				dr.RecordEvent("response_synthesized_from_observation", "warning",
					"blank final response replaced with observed tool evidence",
					"The model produced no final prose after tool-backed execution, so the pipeline preserved the authoritative observed tool output instead of storing an empty assistant message.",
					map[string]any{"content_len": len(result)},
				)
				p.storeTurnDiagnostics(ctx, dr)
			}
		}
	}
	if strings.TrimSpace(result) == "" {
		if dr != nil {
			dr.RecordEvent("turn_failed", "error",
				"standard inference produced empty assistant content",
				"The model and guard loop ended without a usable answer or authoritative tool observation.",
				map[string]any{"failure_class": "empty_standard_finalization"},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		return nil, core.NewError(core.ErrGuardExhausted, "standard inference rejected empty assistant content")
	}

finalizeResponse:
	// Store assistant response with topic tag (matching Rust: append_message_with_topic).
	assistantMsgID := db.NewID()
	topicTag := p.deriveTopicTag(session, result)
	_, storeErr := p.store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, topic_tag)
		 VALUES (?, ?, 'assistant', ?, ?)`,
		assistantMsgID, session.ID, result, topicTag,
	)
	if storeErr != nil {
		log.Error().Err(storeErr).Str("session", session.ID).Msg("failed to store assistant message")
	}

	// Update turn record with inference metadata.
	if _, err := p.store.ExecContext(ctx,
		`UPDATE turns SET tokens_in = ?, tokens_out = ?, model = ? WHERE id = ?`,
		0, 0, "", turnID, // tokens are tracked in inference_costs
	); err != nil {
		p.errBus.ReportIfErr(err, "pipeline", "update_turn_metadata", core.SevWarning)
	}

	// Post-turn ingest (background, tracked by worker pool).
	if cfg.PostTurnIngest && p.ingestor != nil {
		sess := session
		p.bgWorker.Submit("ingestTurn", func(bgCtx context.Context) {
			p.ingestor.IngestTurn(bgCtx, sess)
		})
	}

	// Post-turn embedding ingest + context checkpoint (background).
	p.PostTurnIngest(ctx, session, turnID, result)

	// Nickname refinement (background, tracked by worker pool).
	if cfg.NicknameRefinement && session.TurnCount() >= 4 && p.refiner != nil {
		sess := session
		p.bgWorker.Submit("refineNickname", func(bgCtx context.Context) {
			p.refiner.Refine(bgCtx, sess)
		})
	}

	// Build inference params for trace persistence (Rust parity).
	actualModel := modelIdentityFromInferenceTrace(tr, cfg.ModelOverride)
	params := &InferenceParams{
		ModelRequested: cfg.ModelOverride,
		ModelActual:    actualModel,
		ReactTurns:     turns,
	}
	params.GuardRetried = guardRetried
	if len(finalGuardResult.Violations) > 0 {
		params.GuardViolations = append([]string(nil), finalGuardResult.Violations...)
	}
	if dr != nil {
		dr.RecordEvent("response_finalized", "ok",
			"final response selected for the turn",
			"The system finalized an answer for this turn.",
			map[string]any{
				"react_turns":      turns,
				"guard_violations": params.GuardViolations,
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}

	return &Outcome{
		SessionID:       session.ID,
		MessageID:       msgID,
		TurnID:          turnID,
		Content:         result,
		Model:           actualModel,
		ReactTurns:      turns,
		inferenceParams: params,
	}, nil
}

func modelIdentityFromInferenceTrace(tr *TraceRecorder, fallback string) string {
	for _, key := range []string{
		TraceNSInference + ".routing.winner",
		TraceNSInference + ".model",
	} {
		if v := traceStringMetadata(tr, key); v != "" {
			return v
		}
	}
	return strings.TrimSpace(fallback)
}

func traceStringMetadata(tr *TraceRecorder, key string) string {
	if tr == nil {
		return ""
	}
	v, _ := tr.MetadataValue(key).(string)
	return strings.TrimSpace(v)
}

func annotateSelectedToolSurfaceForRCA(tr *TraceRecorder, session *Session) {
	if tr == nil || session == nil {
		return
	}
	selected := session.SelectedToolDefs()
	names := make([]string, 0, len(selected))
	for _, def := range selected {
		name := strings.TrimSpace(def.Function.Name)
		if name != "" {
			names = append(names, name)
		}
	}
	tr.Annotate(TraceNSInference+".routing.request_tool_count", len(selected))
	tr.Annotate(TraceNSInference+".routing.selected_tool_count", len(selected))
	tr.Annotate(TraceNSInference+".routing.selected_tools", names)
	tr.Annotate(TraceNSInference+".routing.tool_count_source", "session.selected_tool_defs")
}

func concreteDiagnosticsRecorderFromContext(ctx context.Context) *TurnDiagnosticsRecorder {
	if ctx == nil {
		return nil
	}
	v := ctx.Value(diagnosticsRecorderKey{})
	if v == nil {
		return nil
	}
	dr, _ := v.(*TurnDiagnosticsRecorder)
	return dr
}

func (p *Pipeline) verifyAssistantResult(session *Session, content string, tr *TraceRecorder) (VerificationContext, VerificationResult, VerifierSummary) {
	verifyCtx := BuildVerificationContext(session)
	verifyCtx.CertaintyClassifier = p.certaintyClass
	verifyResult := VerifyResponse(content, verifyCtx)
	AnnotateVerifierTrace(tr, verifyResult)
	return verifyCtx, verifyResult, SummarizeVerification(verifyResult)
}

type diagnosticsRecorderKey struct{}

func WithDiagnosticsRecorder(ctx context.Context, dr *TurnDiagnosticsRecorder) context.Context {
	if dr == nil {
		return ctx
	}
	return context.WithValue(ctx, diagnosticsRecorderKey{}, dr)
}

type turnEnvelopePolicyKey struct{}

func WithTurnEnvelopePolicy(ctx context.Context, policy TurnEnvelopePolicy) context.Context {
	return context.WithValue(ctx, turnEnvelopePolicyKey{}, policy)
}

func turnEnvelopePolicyFromContext(ctx context.Context) TurnEnvelopePolicy {
	if ctx == nil {
		return TurnEnvelopePolicy{}
	}
	v := ctx.Value(turnEnvelopePolicyKey{})
	if v == nil {
		return TurnEnvelopePolicy{}
	}
	policy, _ := v.(TurnEnvelopePolicy)
	return policy
}

func (p *Pipeline) maybeExpandTurnEnvelope(ctx context.Context, session *Session, policy TurnEnvelopePolicy, verifyResult VerificationResult, dr *TurnDiagnosticsRecorder) TurnEnvelopePolicy {
	if !policy.AllowRetryExpansion || policy.Weight != TurnWeightLight || session == nil {
		return policy
	}
	if verifyResult.HasIssue("off_topic_social_turn") {
		if dr != nil {
			dr.RecordEvent("turn_envelope_kept_light", "ok",
				"turn envelope stayed minimal for social-turn retry",
				"The system kept the lightweight envelope because widening context would reinforce the off-topic operational drift.",
				map[string]any{
					"weight":            string(policy.Weight),
					"blocking_issue":    "off_topic_social_turn",
					"allow_expansion":   policy.AllowRetryExpansion,
					"lightweight_tools": policy.LightweightToolSurface,
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		return policy
	}
	expanded := policy.Expanded()
	if p.retriever != nil && session.MemoryContext() == "" {
		query := latestUserMessageContentForPipeline(session)
		if query != "" {
			mem := p.retriever.Retrieve(ctx, session.ID, query, 1024)
			if mem != "" {
				session.SetMemoryContext(mem)
			}
		}
	}
	if _, err := expanded.applyToolPolicy(ctx, session, p.pruner); err != nil {
		log.Debug().Err(err).Str("session", session.ID).Msg("turn envelope expansion tool policy failed")
	}
	if dr != nil {
		dr.RecordEvent("turn_envelope_expanded", "ok",
			"turn envelope widened for retry",
			"The system widened context and tool access before retrying.",
			map[string]any{
				"from_weight": string(policy.Weight),
				"to_weight":   string(expanded.Weight),
				"reason":      expanded.Reason,
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	return expanded
}

func latestUserMessageContentForPipeline(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

func approximateSessionTokens(session *Session) int {
	if session == nil {
		return 0
	}
	totalChars := 0
	for _, m := range session.Messages() {
		totalChars += len(m.Content)
	}
	return int(math.Ceil(float64(totalChars) / 4.0))
}

func classifyContextPressure(tokens, tools int) string {
	switch {
	case tokens >= 8000 || tools >= 15:
		return "high"
	case tokens >= 5000 || tools >= 8:
		return "medium"
	default:
		return "low"
	}
}

// prepareStreamInference sets up streaming inference via the StreamPreparer interface.
// Returns the fully-prepared LLM request in Outcome.StreamRequest so the SSE handler
// uses the same context (session history, memory, tools, system prompt) as standard inference.
//
// IMPORTANT (Rule 7.2): The SSE handler MUST call Pipeline.FinalizeStream after
// streaming completes, passing the assembled content. This ensures post-turn
// behavior (memory ingest, embedding, observer dispatch, assistant storage,
// nickname refinement) runs identically to the standard path.
func (p *Pipeline) prepareStreamInference(ctx context.Context, cfg Config, session *Session, msgID string) (*Outcome, error) {
	ctx = core.WithSessionID(ctx, session.ID)
	ctx = core.WithChannelLabel(ctx, cfg.ChannelLabel)

	var streamReq *llm.Request
	if p.streamer != nil {
		req, err := p.streamer.PrepareStream(ctx, session)
		if err != nil {
			return nil, core.WrapError(core.ErrLLM, "stream preparation failed", err)
		}
		streamReq = req
	}

	return &Outcome{
		SessionID:     session.ID,
		MessageID:     msgID,
		Stream:        true,
		StreamRequest: streamReq,
		streamSession: session,
		streamConfig:  &cfg,
	}, nil
}

// FinalizeStream runs post-turn pipeline work after streaming completes.
// This is the streaming-parity guarantee (Rule 7.2): the same post-turn
// behavior that runs for standard inference also runs for streaming.
//
// The SSE handler MUST call this after the chunk loop closes, passing
// the assembled full content. Without this call, streaming turns will
// not have memory ingestion, embeddings, observer dispatch, assistant
// message storage, or nickname refinement.
func (p *Pipeline) FinalizeStream(ctx context.Context, outcome *Outcome, assembledContent string) error {
	if outcome == nil || outcome.streamSession == nil {
		return nil
	}
	session := outcome.streamSession
	cfg := outcome.streamConfig
	if cfg == nil {
		defaultCfg := PresetStreaming()
		cfg = &defaultCfg
	}
	turnID := outcome.TurnID
	assembledContent = strings.TrimSpace(assembledContent)
	if assembledContent == "" {
		err := core.NewError(core.ErrGuardExhausted, "stream finalization rejected empty assistant content")
		log.Warn().Str("session", session.ID).Str("turn_id", turnID).Msg("stream finalization rejected empty assistant content")
		if dr := outcome.streamDiagnostics; dr != nil {
			dr.SetSummaryField("session_id", session.ID)
			dr.SetSummaryField("turn_id", turnID)
			dr.SetSummaryField("channel", cfg.ChannelLabel)
			dr.SetSummaryField("status", "degraded")
			dr.SetSummaryField("primary_diagnosis", "empty_stream_finalization")
			dr.SetSummaryField("diagnosis_confidence", 0.95)
			dr.SetSummaryField("user_narrative", "The model stream ended without a usable answer, so the turn stopped before producing verified content.")
			dr.SetSummaryField("operator_narrative", "Streaming finalization rejected empty assistant content after the model stream closed.")
			dr.RecordEvent("turn_failed", "error",
				"stream finalization rejected empty assistant content",
				"The model stream ended without a usable answer.",
				map[string]any{
					"failure_class": "empty_stream_finalization",
				},
			)
			preSummary := dr.SummarySnapshot()
			for _, rec := range TerminalFailureRecommendations(err, preSummary) {
				dr.AddRecommendation(rec)
			}
			summary, events := dr.Finish("degraded")
			p.storeTurnDiagnostics(ctx, dr)
			return NewTerminalFailure(err, summary, events)
		}
		return err
	}
	if guards := p.guardsForPreset(cfg.GuardSet); guards != nil {
		guardCtx := p.buildGuardContext(session)
		guardResult := guards.ApplyFullWithContext(assembledContent, guardCtx)
		if guardResult.Blocked || guardResult.RetryRequested {
			reason := guardResult.BlockReason
			if reason == "" {
				reason = guardResult.RetryReason
			}
			if reason == "" {
				reason = "stream finalization guard rejected assistant content"
			}
			err := core.NewError(core.ErrGuardExhausted, "stream finalization rejected assistant content: "+reason)
			log.Warn().
				Str("session", session.ID).
				Str("turn_id", turnID).
				Strs("violations", guardResult.Violations).
				Str("reason", reason).
				Msg("stream finalization rejected assistant content")
			if dr := outcome.streamDiagnostics; dr != nil {
				dr.SetSummaryField("session_id", session.ID)
				dr.SetSummaryField("turn_id", turnID)
				dr.SetSummaryField("channel", cfg.ChannelLabel)
				dr.SetSummaryField("status", "degraded")
				dr.SetSummaryField("primary_diagnosis", "stream_guard_rejected")
				dr.SetSummaryField("diagnosis_confidence", 0.92)
				dr.SetSummaryField("user_narrative", "The streamed answer did not satisfy the required response contract, so the turn stopped before storing verified content.")
				dr.SetSummaryField("operator_narrative", "Streaming finalization rejected assistant content through the central guard chain.")
				dr.RecordEvent("turn_failed", "error",
					"stream finalization rejected assistant content",
					"The streamed answer did not satisfy the required response contract.",
					map[string]any{
						"failure_class": "stream_guard_rejected",
						"guard_reason":  reason,
						"violations":    guardResult.Violations,
					},
				)
				preSummary := dr.SummarySnapshot()
				for _, rec := range TerminalFailureRecommendations(err, preSummary) {
					dr.AddRecommendation(rec)
				}
				summary, events := dr.Finish("degraded")
				p.storeTurnDiagnostics(ctx, dr)
				return NewTerminalFailure(err, summary, events)
			}
			return err
		}
		assembledContent = strings.TrimSpace(guardResult.Content)
		if assembledContent == "" {
			return core.NewError(core.ErrGuardExhausted, "stream finalization rejected empty guarded assistant content")
		}
	}
	outcome.Content = assembledContent

	// Store assistant response with topic tag.
	assistantMsgID := db.NewID()
	topicTag := p.deriveTopicTag(session, assembledContent)
	_, storeErr := p.store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, topic_tag)
		 VALUES (?, ?, 'assistant', ?, ?)`,
		assistantMsgID, session.ID, assembledContent, topicTag,
	)
	if storeErr != nil {
		log.Error().Err(storeErr).Str("session", session.ID).Msg("failed to store streaming assistant message")
		return core.WrapError(core.ErrDatabase, "failed to store streaming assistant message", storeErr)
	}

	// Post-turn ingest (background, tracked by worker pool).
	if cfg.PostTurnIngest && p.ingestor != nil {
		sess := session
		p.bgWorker.Submit("streamIngestTurn", func(bgCtx context.Context) {
			p.ingestor.IngestTurn(bgCtx, sess)
		})
	}

	// Post-turn embedding ingest + context checkpoint (background).
	p.PostTurnIngest(ctx, session, turnID, assembledContent)

	// Nickname refinement (background).
	if cfg.NicknameRefinement && session.TurnCount() >= 4 && p.refiner != nil {
		sess := session
		p.bgWorker.Submit("streamRefineNickname", func(bgCtx context.Context) {
			p.refiner.Refine(bgCtx, sess)
		})
	}

	p.annotateModelShiftNotice(ctx, outcome, session.ID, turnID)
	if dr := outcome.streamDiagnostics; dr != nil {
		dr.RecordEvent("response_finalized", "ok",
			"streaming final response selected for the turn",
			"The system finalized a streamed answer for this turn.",
			map[string]any{
				"content_len": len(assembledContent),
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	if outcome.ModelShiftFrom != "" {
		p.dashNotify("model_shift", map[string]any{
			"session_id": session.ID,
			"turn_id":    turnID,
			"from":       outcome.ModelShiftFrom,
			"to":         outcome.ModelShiftTo,
			"degraded":   outcome.ModelShiftDegraded,
			"warning":    outcome.ModelShiftWarning,
		})
	}

	log.Debug().Str("session", session.ID).Int("content_len", len(assembledContent)).Msg("stream post-turn finalized")
	return nil
}

// ── Inference Preparation (Rust parity) ───────────────────────────────────

// InferencePrep holds the result of BuildAndPrepareInference.
// Carries the selected model, trace annotations, and any system notes
// that should be injected before running the LLM.
type InferencePrep struct {
	SelectedModel string   // Model chosen by router or override
	SystemNotes   []string // System-level notes to inject (retrieval context, task state)
	Escalated     bool     // Whether model was escalated from a lower tier
	TraceModel    string   // Model name for trace annotation
	TraceProvider string   // Provider name for trace annotation
}

// BuildAndPrepareInference performs structured inference preparation:
// model selection, trace annotation, and system note collection.
// Matches Rust's build_and_prepare_inference().
//
// This is the boundary between pipeline orchestration and LLM execution:
// everything before this point is routing/context, everything after is inference.
func (p *Pipeline) BuildAndPrepareInference(ctx context.Context, cfg Config, session *Session, tr *TraceRecorder, turnID string) *InferencePrep {
	prep := &InferencePrep{}

	// Model selection: override takes precedence, then router.
	if cfg.ModelOverride != "" {
		prep.SelectedModel = cfg.ModelOverride
		prep.TraceModel = cfg.ModelOverride
		prep.TraceProvider = "override"
	} else if p.llmSvc != nil {
		// Use the router to select the best model.
		userContent := ""
		msgs := session.Messages()
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "user" {
				userContent = msgs[i].Content
				break
			}
		}
		target := p.llmSvc.Router().Select(&llm.Request{
			Messages: []llm.Message{{Role: "user", Content: userContent}},
		})
		model := llm.ModelSpecForTarget(target)
		if model == "" {
			model = p.llmSvc.Primary()
		}
		prep.SelectedModel = model
		prep.TraceModel = model
		prep.TraceProvider = "routed"
	}

	// Trace annotation.
	AnnotateInferenceTrace(tr, prep.TraceModel, prep.TraceProvider, prep.Escalated)

	return prep
}

// PrepareForInference performs post-retrieval preparation before inference:
// injects retrieval context as system notes and leaves final prompt compaction
// to request assembly.
// Matches Rust's prepare_for_inference().
func (p *Pipeline) PrepareForInference(ctx context.Context, session *Session, memoryBlock string, budgetTier int, policy TurnEnvelopePolicy) {
	// A short affirmation/continuation of a pending action is contextualized into
	// a continuation directive (SetTurnExecutionNote). Such a turn is NOT social
	// chitchat — framing it as a lightweight greeting makes the model answer with
	// a non-sequitur ("yes, go ahead" -> "Hey there!") and drops the pending
	// action. Suppress Conversation Mode whenever a continuation/correction
	// directive is active for the turn.
	if session != nil && policy.Weight == TurnWeightLight && session.TaskIntent() == "conversational" &&
		strings.TrimSpace(session.TurnExecutionNote()) == "" {
		session.AddSystemMessage("[Conversation Mode]\nReply briefly and naturally to a lightweight social or colloquial greeting. Do not mention sandbox state, workspace paths, vault access, memory state, or runtime status unless the user explicitly asks about them.")
	}

	// 1. Inject memory retrieval context as a system note.
	// This was already done in the memory retrieval stage (session.SetMemoryContext),
	// but we ensure it's present in the messages.
	if memoryBlock != "" {
		// Memory context is already set; verify it appears in messages.
		found := false
		for _, m := range session.Messages() {
			if m.Role == "system" && strings.Contains(m.Content, "[Memory Context]") {
				found = true
				break
			}
		}
		if !found {
			session.AddSystemMessage("[Memory Context]\n" + memoryBlock)
		}
	}

	// 2. Context snapshot for checkpoint persistence (handled by post-turn).
	// The snapshot is persisted asynchronously in PostTurnIngest → maybeCheckpoint.
}

// precomputeGuardScores runs lightweight pre-computation before the guard chain,
// populating the GuardContext with scores that individual guards can use (Wave 8, #71).
// This avoids redundant work when multiple guards need the same signals.
func precomputeGuardScores(ctx *GuardContext, content string) {
	if ctx == nil {
		return
	}

	// Pre-compute intent classification if not already set. The semantic
	// classifier is authoritative (Rule 8); the keyword registry is the
	// fallback only when it abstains (low margin / no embedder) so the
	// substring brittleness can no longer DECIDE a gating intent
	// ("what model of laptop" -> model_identity; "balance" -> financial_action).
	if len(ctx.Intents) == 0 && ctx.UserPrompt != "" {
		var intent Intent
		if ctx.intentClassifier != nil {
			if si, conf := ctx.intentClassifier.Classify(context.Background(), ctx.UserPrompt); conf > 0 {
				intent = si
			}
		}
		if intent == "" {
			intent, _ = NewIntentRegistry().Classify(ctx.UserPrompt)
		}
		ctx.Intents = append(ctx.Intents, string(intent))
	}

	// Pre-compute semantic scores for common guard signals.
	if ctx.SemanticScores == nil {
		ctx.SemanticScores = make(map[string]float64)
	}

	lower := strings.ToLower(content)

	// Financial claim score: how strongly does the content claim financial actions?
	financialScore := 0.0
	for _, claim := range financialActionClaims {
		if strings.Contains(lower, claim) {
			financialScore += 0.2
		}
	}
	if financialScore > 1.0 {
		financialScore = 1.0
	}
	ctx.SemanticScores["financial_claim"] = financialScore

	// Repetition score: overlap with previous assistant message.
	if ctx.PreviousAssistant != "" {
		ctx.SemanticScores["prev_overlap"] = tokenOverlapRatio(content, ctx.PreviousAssistant)
	}

	// Identity claim score: does the content make identity claims?
	identityScore := 0.0
	for _, marker := range foreignIdentityMarkers {
		if strings.Contains(lower, marker) {
			identityScore = 1.0
			break
		}
	}
	ctx.SemanticScores["identity_claim"] = identityScore

	// Embedding-backed semantic category scores (NARRATED_DELEGATION,
	// TASK_DEFERRAL, FALSE_COMPLETION, CAPABILITY_DENIAL, FINANCIAL_ACTION_CLAIM).
	// Centroids are cached on the classifier; only the response is embedded here.
	if ctx.semanticScorer != nil {
		for cat, score := range ctx.semanticScorer.Scores(context.Background(), content) {
			ctx.SemanticScores[cat] = score
		}
	}
}

// resolveSession finds or creates a session based on the resolution mode.
func (p *Pipeline) resolveSession(ctx context.Context, cfg Config, input Input) (*Session, error) {
	switch cfg.SessionResolution {
	case SessionFromBody:
		if input.SessionID != "" {
			return p.loadSession(ctx, input)
		}
		return p.createSession(ctx, input)

	case SessionFromChannel:
		scope := fmt.Sprintf("%s:%s", input.Platform, input.ChatID)
		row := p.store.QueryRowContext(ctx,
			`SELECT id FROM sessions WHERE agent_id = ? AND scope_key = ? AND status = 'active'
			 ORDER BY created_at DESC LIMIT 1`,
			input.AgentID, scope,
		)
		var sessionID string
		if err := row.Scan(&sessionID); err == nil {
			return p.loadSessionByID(ctx, sessionID, input)
		}
		return p.createSessionWithScope(ctx, input, scope)

	case SessionDedicated:
		return p.createSession(ctx, input)
	}
	return nil, core.NewError(core.ErrConfig, "unknown session resolution mode")
}

func (p *Pipeline) loadSession(ctx context.Context, input Input) (*Session, error) {
	sess := NewSession(input.SessionID, input.AgentID, input.AgentName)
	p.applyRuntimeSessionContext(sess, input)

	if err := p.store.RequireSessionExists(ctx, input.SessionID); err != nil {
		return nil, err
	}

	rows, err := p.store.QueryContext(ctx,
		`SELECT role, content, COALESCE(content_parts_json, ''), COALESCE(topic_tag, '')
		   FROM (
		     SELECT rowid, role, content, content_parts_json, created_at, topic_tag
		       FROM session_messages
		      WHERE session_id = ?
		      ORDER BY datetime(created_at) DESC, rowid DESC
		      LIMIT 50
		   )
		  ORDER BY datetime(created_at) ASC, rowid ASC`,
		input.SessionID,
	)
	if err != nil {
		log.Warn().Err(err).Str("session_id", input.SessionID).Msg("failed to load session history, continuing without context")
		return sess, nil
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var role, content, contentPartsJSON, topicTag string
		if err := rows.Scan(&role, &content, &contentPartsJSON, &topicTag); err != nil {
			continue
		}
		switch role {
		case "user":
			parts, err := llm.UnmarshalContentPartsJSON(contentPartsJSON)
			if err != nil {
				log.Warn().Err(err).Str("session_id", input.SessionID).Msg("failed to restore multimodal content parts; using text projection")
			}
			sess.AddUserMessageWithParts(content, parts, topicTag)
		case "assistant":
			sess.AddAssistantMessageWithTopic(content, nil, topicTag)
		case "system":
			sess.AddSystemMessage(content)
		}
	}
	p.restoreRecentInspectionRoot(ctx, sess)
	p.restoreRecentFailedSources(ctx, sess)
	return sess, nil
}

// recentToolCallScanLimit bounds how many recent tool calls loadSession inspects
// for cross-turn web-source failures. maxFailedSourcesInSummary bounds how many
// distinct dead sources are named in the model-facing hint to keep it token-cheap.
const (
	recentToolCallScanLimit   = 40
	maxFailedSourcesInSummary = 6
)

// restoreRecentFailedSources rehydrates web sources that already failed
// permanently in earlier turns so the per-turn ReAct loop (rebuilt every turn,
// blind to cross-turn repeats) stops re-attempting them and the model is told
// not to. It mirrors restoreRecentInspectionRoot's durable-tool-evidence hook.
//
// A 404 is recorded by the fetch tool as a SUCCESSFUL call whose body carries
// the status line, so failures are classified from the output, not the status
// column; only permanent failures count (see agenttools.IsPermanentWebFailure).
func (p *Pipeline) restoreRecentFailedSources(ctx context.Context, sess *Session) {
	if p == nil || p.store == nil || sess == nil || strings.TrimSpace(sess.ID) == "" {
		return
	}
	rows, err := p.store.QueryContext(ctx,
		`SELECT tc.tool_name, tc.input, COALESCE(tc.status, ''), substr(COALESCE(tc.output, ''), 1, 400)
		   FROM tool_calls tc
		   JOIN turns t ON t.id = tc.turn_id
		  WHERE t.session_id = ?
		  ORDER BY datetime(tc.created_at) DESC, tc.rowid DESC
		  LIMIT ?`,
		sess.ID, recentToolCallScanLimit,
	)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]int)
	var order []string // most-recent-first, for a stable summary
	for rows.Next() {
		var toolName, input, status, output string
		if err := rows.Scan(&toolName, &input, &status, &output); err != nil {
			continue
		}
		fingerprint, ok := agenttools.WebSourceFingerprint(toolName, input)
		if !ok {
			continue
		}
		if !agenttools.IsPermanentWebFailure(status, output) {
			continue
		}
		if counts[fingerprint] == 0 {
			order = append(order, fingerprint)
		}
		counts[fingerprint]++
	}
	if len(counts) == 0 {
		return
	}
	sess.SetPriorFailedSources(counts)
	sess.SetPriorFailedSourcesSummary(buildFailedSourcesSummary(order))
	log.Info().
		Str("session_id", sess.ID).
		Int("failed_sources", len(counts)).
		Strs("sources", redactSourcesForLog(order)).
		Msg("seeded cross-turn previously-failed web sources for this turn")
}

// redactSourcesForLog strips secret-bearing material from failed-source
// identifiers before they reach the logs. URLs keep scheme://host/path (enough
// for triage) but drop the query string (api_key/token/signature live there) and
// any userinfo; non-URL search-query fingerprints are truncated rather than
// logged verbatim. The unredacted fingerprint is still used for dedup and the
// model-facing hint, where the full request identity is required.
func redactSourcesForLog(sources []string) []string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = redactSourceForLog(s)
	}
	return out
}

func redactSourceForLog(s string) string {
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return truncateChars(s, 32) // a search query, not a URL
	}
	if q := strings.IndexByte(s, '?'); q >= 0 {
		s = s[:q]
	}
	if scheme := strings.Index(s, "://"); scheme >= 0 {
		authorityAndPath := s[scheme+3:]
		slash := strings.IndexByte(authorityAndPath, '/')
		authority := authorityAndPath
		if slash >= 0 {
			authority = authorityAndPath[:slash]
		}
		if at := strings.IndexByte(authority, '@'); at >= 0 {
			s = s[:scheme+3] + authorityAndPath[at+1:]
		}
	}
	return s
}

func buildFailedSourcesSummary(sources []string) string {
	if len(sources) == 0 {
		return ""
	}
	shown := sources
	if len(shown) > maxFailedSourcesInSummary {
		shown = shown[:maxFailedSourcesInSummary]
	}
	return "These sources already failed in earlier turns and will not succeed on retry; do NOT call web tools against them again. " +
		"If you still need this information, try a different URL pattern or a different source, or tell the operator the source is unreachable.\n" +
		"Failed sources: " + strings.Join(shown, ", ")
}

func (p *Pipeline) restoreRecentInspectionRoot(ctx context.Context, sess *Session) {
	if p == nil || p.store == nil || sess == nil || strings.TrimSpace(sess.ID) == "" {
		return
	}
	rows, err := p.store.QueryContext(ctx,
		`SELECT tc.tool_name, tc.input
		   FROM tool_calls tc
		   JOIN turns t ON t.id = tc.turn_id
		  WHERE t.session_id = ?
		    AND tc.status = 'success'
		    AND tc.tool_name IN ('glob_files', 'list_directory', 'search_files', 'read_file', 'inventory_projects')
		  ORDER BY datetime(tc.created_at) DESC, tc.rowid DESC
		  LIMIT 20`,
		sess.ID,
	)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var toolName, rawInput string
		if err := rows.Scan(&toolName, &rawInput); err != nil {
			continue
		}
		root := inspectionRootFromToolInput(toolName, rawInput, sess.AllowedPaths)
		if root == "" {
			continue
		}
		sess.SetInspectionTargetRoots([]string{root})
		sess.SetInspectionTargetSummary(fmt.Sprintf("This turn continues the prior filesystem inspection root: %s. Inspect this target directly with list_directory, glob_files, or read_file before answering. Do not claim inability unless a tool call against this target fails.", root))
		return
	}
}

func inspectionRootFromToolInput(toolName, rawInput string, allowedPaths []string) string {
	if strings.TrimSpace(rawInput) == "" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(rawInput), &fields); err != nil {
		return ""
	}
	for _, key := range []string{"path", "root", "directory", "dir"} {
		value, ok := fields[key].(string)
		if !ok {
			continue
		}
		root := cleanDurableInspectionRoot(toolName, value, allowedPaths)
		if root != "" {
			return root
		}
	}
	return ""
}

func cleanDurableInspectionRoot(toolName, value string, allowedPaths []string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed == "." || !filepath.IsAbs(trimmed) {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if toolName == "read_file" {
		cleaned = filepath.Dir(cleaned)
	}
	for _, allowed := range allowedPaths {
		allowed = filepath.Clean(strings.TrimSpace(allowed))
		if allowed == "" {
			continue
		}
		if cleaned == allowed || strings.HasPrefix(cleaned, allowed+string(filepath.Separator)) {
			return cleaned
		}
	}
	return ""
}

func (p *Pipeline) loadSessionByID(ctx context.Context, sessionID string, input Input) (*Session, error) {
	input.SessionID = sessionID
	return p.loadSession(ctx, input)
}

func (p *Pipeline) createSession(ctx context.Context, input Input) (*Session, error) {
	// Use a unique scope per session (platform + session ID) to avoid
	// UNIQUE constraint on (agent_id, scope_key) for active sessions.
	id := db.NewID()
	scopeKey := input.Platform + ":" + id
	return p.createSessionWithID(ctx, input, id, scopeKey)
}

func (p *Pipeline) createSessionWithScope(ctx context.Context, input Input, scopeKey string) (*Session, error) {
	return p.createSessionWithID(ctx, input, db.NewID(), scopeKey)
}

func (p *Pipeline) createSessionWithID(ctx context.Context, input Input, id, scopeKey string) (*Session, error) {
	_, err := p.store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		id, input.AgentID, scopeKey,
	)
	if err != nil {
		return nil, err
	}
	sess := NewSession(id, input.AgentID, input.AgentName)
	p.applyRuntimeSessionContext(sess, input)
	return sess, nil
}

func (p *Pipeline) applyRuntimeSessionContext(sess *Session, input Input) {
	sess.Channel = input.Platform
	sess.ReplyRecipient = input.ChatID
	sess.Workspace = p.workspace
	sess.AllowedPaths = append([]string(nil), p.allowedPaths...)
	sess.SetReadOnlyToolSurface(input.ReadOnlyToolSurface)
	sess.SetAutonomous(input.Autonomous)
}

// expandShortFollowup detects short reactions and prepends prior context.
func (p *Pipeline) expandShortFollowup(session *Session, content string) string {
	if len(content) < 20 && session.TurnCount() > 0 {
		prior := session.LastAssistantContent()
		if prior != "" {
			prefix := prior
			if len(prefix) > 200 {
				prefix = prefix[:200] + "..."
			}
			return fmt.Sprintf("[Regarding your previous response: %q]\n\n%s", prefix, content)
		}
	}
	return content
}

// tryShortcut dispatches shortcuts via the ShortcutHandler system.
// trySkillFirst attempts to match user input against registered skill triggers.
// Skills are only dispatched if skill-first is enabled, authority is Creator,
// and the skill matcher is wired. Mirrors Rust's try_skill_first() in inference.rs.
func (p *Pipeline) trySkillFirst(ctx context.Context, cfg Config, authority core.AuthorityLevel, session *Session, content string) *Outcome {
	if !cfg.SkillFirstEnabled || authority != core.AuthorityCreator || p.skills == nil {
		return nil
	}
	return p.skills.TryMatch(ctx, session, content)
}

// tryShortcut evaluates the shortcut handler system against user input.
// Uses DispatchShortcut with rich context (correction_turn, delegation_provenance)
// so handlers can make context-aware decisions about whether to match.
func (p *Pipeline) tryShortcut(ctx context.Context, session *Session, content string, correctionTurn bool, channelLabel string) *Outcome {
	sctx := &ShortcutContext{
		CorrectionTurn:          correctionTurn,
		DelegationProvenance:    false, // Set by caller when applicable
		HasConversationContext:  session.TurnCount() > 0,
		AgentName:               session.AgentName,
		CapabilitySummary:       "",
		ConfiguredAccessSummary: "",
		SessionTurnCount:        session.TurnCount(),
		PreviousAssistantText:   session.LastAssistantContent(),
		ChannelLabel:            channelLabel,
	}
	// Capability / configured-access summaries are no longer consumed by any
	// shortcut: those runtime-state questions are grounded in the model prompt
	// (agent.PromptConfig.CapabilitySummary / ConfiguredAccessSummary) and
	// answered by the model, not short-circuited with verbatim scaffolding.

	result := DispatchShortcut(DefaultShortcutHandlers(), content, sctx)
	if result == nil {
		return nil
	}

	return &Outcome{
		SessionID: session.ID,
		Content:   result.Content,
	}
}

func synthesizePipelineResultFromToolObservations(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	var toolResults []string
	for i := len(msgs) - 1; i >= 0 && len(toolResults) < 5; i-- {
		if msgs[i].Role != "tool" {
			continue
		}
		content := strings.TrimSpace(msgs[i].Content)
		if content == "" {
			continue
		}
		if agenttools.OperationClassForName(msgs[i].Name) == agenttools.OperationWebRead &&
			agenttools.WebReadOutputHasOnlyTransportStatus(content) {
			continue
		}
		if len(content) > 200 {
			content = content[:200] + "..."
		}
		toolResults = append(toolResults, content)
	}
	if len(toolResults) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, result := range toolResults {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(result)
	}
	return sb.String()
}

func projectCountOnlyResultFromToolEvidence(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil || !countOnlyContractRe.MatchString(ctx.UserPrompt) || isFutureScopedOutputContract(ctx.UserPrompt) {
		return content, false
	}
	if bareDigitsRe.MatchString(strings.TrimSpace(content)) {
		return content, false
	}
	for i := len(ctx.ToolResults) - 1; i >= 0; i-- {
		tr := ctx.ToolResults[i]
		if toolResultSignalsFailure(tr) {
			continue
		}
		if numeric, ok := exactNumericToolOutput(tr.Output); ok {
			return numeric, true
		}
	}
	for i := len(ctx.ToolResults) - 1; i >= 0; i-- {
		tr := ctx.ToolResults[i]
		if toolResultSignalsFailure(tr) || tr.Inspection == nil {
			continue
		}
		return strconv.Itoa(tr.Inspection.Count), true
	}
	return content, false
}

func exactNumericToolOutput(output string) (string, bool) {
	fields := strings.Fields(strings.TrimSpace(output))
	if len(fields) == 0 {
		return "", false
	}
	first := fields[0]
	if !bareDigitsRe.MatchString(first) {
		return "", false
	}
	for _, field := range fields[1:] {
		if field != first || !bareDigitsRe.MatchString(field) {
			return "", false
		}
	}
	return first, true
}
