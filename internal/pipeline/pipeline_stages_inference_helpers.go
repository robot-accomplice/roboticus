// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"errors"
	"strings"
	"time"

	"kopos/internal/agent"
	"kopos/internal/core"
	"kopos/internal/llm"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/retrypolicy"
	"kopos/internal/pipeline/trace"
	"kopos/internal/pipeline/turndiag"
	"kopos/internal/pipeline/turnpolicy"

	"github.com/rs/zerolog/log"
)

// applyToolEvidenceProjection installs a deterministically projected response
// over the model output, re-applies the guard chain, and records a projection
// event. Mutates result/finalGuardResult/guardRun in place via pointers so the
// four projection call sites in runStandardInferenceWithTrace collapse to one
// shared implementation (verbatim behavior; ~120-line function cap).
func (p *Pipeline) applyToolEvidenceProjection(ctx context.Context, session *Session, activeGuards *guards.GuardChain, guardRun *GuardRetryRun, result *string, finalGuardResult *guards.ApplyResult, dr *turndiag.TurnDiagnosticsRecorder, projected, event, summary, narrative string) {
	previous := *result
	*result = projected
	guardRun.Content = projected
	if activeGuards != nil {
		*finalGuardResult = activeGuards.ApplyFullWithContext(*result, p.buildGuardContext(session))
		guardRun.FinalGuardResult = *finalGuardResult
	}
	if dr != nil {
		// Record the BEFORE and AFTER, not just the after: a projection replaces the
		// model's answer, so a "wrong projection fired / shouldn't have" RCA needs to
		// see what was discarded and whether it diverged (audit Group E4, 2026-06-17).
		dr.RecordEvent(event, "ok", summary, narrative, map[string]any{
			"selected_head":      diagSnippet(projected, 200),
			"selected_len":       len(projected),
			"previous_head":      diagSnippet(previous, 200),
			"selection_diverged": strings.TrimSpace(projected) != strings.TrimSpace(previous),
		})
		p.storeTurnDiagnostics(ctx, dr)
	}
}

// recordPreInferenceDiagnostics records request-size/context-pressure summary
// fields and the context_pressure_assessed event before inference, then wires
// the diagnostics recorder as the inference observer. Returns the (possibly
// observer-augmented) context. Extracted verbatim from
// runStandardInferenceWithTrace (~120-line function cap).
func (p *Pipeline) recordPreInferenceDiagnostics(ctx context.Context, session *Session, cfg Config, policy turnpolicy.TurnEnvelopePolicy, turnID string, dr *turndiag.TurnDiagnosticsRecorder) context.Context {
	if dr != nil {
		messages := session.Messages()
		msgCount := len(messages)
		selectedTools := session.SelectedToolDefs()
		toolCount := len(selectedTools)
		// Rule 14: the bare tool COUNT is useless for diagnosing tool-surfacing bugs
		// (you cannot tell whether the required tool — e.g. orchestrate-subagents on a
		// delegation turn — actually reached the surface). Record the ordered tool NAMES
		// actually sent so a missing/pruned required tool is provable from recorded state.
		toolNames := make([]string, 0, toolCount)
		for _, def := range selectedTools {
			toolNames = append(toolNames, def.Function.Name)
		}
		approxTokens := approximateSessionTokens(session)
		// The tool-schema preamble is rendered inline into the system block and is
		// often the dominant term on a tool-heavy turn, so the pressure signal must
		// see it; a messages-only figure is blind to exactly the turns that overflow.
		toolTokens := toolSchemaTokens(selectedTools)
		assembledApproxTokens := approxTokens + toolTokens
		// The window of the route this turn will ACTUALLY be served by, resolved the same way the
		// dispatch guard resolves it, so the pressure rating and the refusal cannot disagree about
		// what the limit is. 0 when no route resolves, which falls back to absolute thresholds.
		window, windowSource := 0, ""
		if p.llmSvc != nil {
			window, windowSource = p.llmSvc.EffectiveContextWindow(ctx, selectedTools)
		}
		pressure := classifyContextPressure(assembledApproxTokens, toolCount, window)
		dr.SetSummaryField("turn_id", turnID)
		dr.SetSummaryField("session_id", session.ID)
		dr.SetSummaryField("channel", cfg.ChannelLabel)
		dr.SetSummaryField("request_messages", msgCount)
		// request_messages_json is NOT set here: these are the session messages before context
		// assembly. The llm layer records the assembled request at each attempt start, on the
		// complete and stream paths alike (KOP-380).
		dr.SetSummaryField("request_tools", toolCount)
		dr.SetSummaryField("request_approx_tokens", approxTokens)
		// Rule 14: record the tool-schema preamble and the assembled total separately
		// so a context-window overflow (dominated by the tool preamble, not the
		// conversation) is provable from recorded state instead of inferred.
		dr.SetSummaryField("request_tool_schema_tokens", toolTokens)
		// The ESTIMATE above cannot be used to check itself. Capture the real schema payload so a
		// context overflow blamed on token-dense tool JSON is falsifiable from recorded state.
		dr.SetSummaryField("request_tool_schemas_json", captureToolSchemas(selectedTools))
		dr.SetSummaryField("request_assembled_tokens", assembledApproxTokens)
		dr.SetSummaryField("context_pressure", pressure)
		dr.SetSummaryField("user_narrative", "")
		dr.SetSummaryField("operator_narrative", "")
		dr.RecordEvent("context_pressure_assessed", "ok",
			"context pressure assessed before inference",
			"Checked request size and tool/context pressure before asking the model.",
			map[string]any{
				"messages":         msgCount,
				"tools":            toolCount,
				"tool_names":       toolNames,
				"approx_tokens":    approxTokens,
				"context_pressure": pressure,
				// Rule 13: the window the rating was made against, and where that number came
				// from. Without them "high" and "low" are unreadable after the fact, because the
				// same token count means either one depending on the route that served the turn.
				// 0 and "" mean no route resolved, so the absolute thresholds decided it.
				"context_window":        window,
				"context_window_source": windowSource,
				// The rating is made on approx_tokens PLUS the tool-schema preamble, so the event
				// could not previously be checked against its own inputs: it recorded only the
				// messages term. Recording the total the rating actually used closes that.
				"assembled_tokens":    assembledApproxTokens,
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
	return ctx
}

// recordGuardOutcomeDiagnostics emits the guard-retry/contract/suppression
// diagnostic events, logs the guard-chain evaluation, and builds the per-guard
// dashboard trace. Extracted verbatim from runStandardInferenceWithTrace's
// guard-chain tail; reads guard state only, never mutating the response
// (~120-line function cap).
func (p *Pipeline) recordGuardOutcomeDiagnostics(ctx context.Context, session *Session, cfg Config, tr *trace.TraceRecorder, dr *turndiag.TurnDiagnosticsRecorder, guardRun GuardRetryRun, guardResult guards.ApplyResult, guardRetried bool, activeGuards *guards.GuardChain, guardStart time.Time) {
	// A turn-ceiling stop is recorded WHETHER OR NOT a guard retried, because the two facts are
	// unrelated. This block used to be nested inside `if guardRetried`, which meant the PRIMARY case
	// -- a run that exhausts its turn budget on the first attempt with no guard ever firing -- wrote
	// neither the event nor the diagnosis. A partial answer salvaged at the ceiling was recorded in
	// RCA as an ordinary successful turn: precisely the outcome the comment below claims to prevent,
	// wearing an accurate-sounding description of a code path that could not run. (KOP-104 (#338))
	if dr != nil && guardRun.TurnCeilingHit {
		// The delivered answer is what the loop salvaged at the turn ceiling, not a completed
		// task. Without this the turn looks indistinguishable from a normal success in RCA.
		dr.SetSummaryField("primary_diagnosis", "turn_ceiling_partial_answer")
		dr.RecordEvent("turn_ceiling_partial_answer", "warning",
			"answer delivered from work salvaged at the turn ceiling",
			"The run exhausted its turn budget and was not extended, so the framework delivered the work completed so far instead of discarding it. The answer may be incomplete.",
			map[string]any{"turns": guardRun.Turns, "answer_len": len(guardRun.Content)})
		if !guardRetried {
			// The guard-retry branch below stores on its own; storing here as well would write the
			// same snapshot twice on a contended database for no additional record.
			p.storeTurnDiagnostics(ctx, dr)
		}
	}
	if dr != nil && guardRetried {
		// Count the ACTUAL number of guard-triggered re-inferences (including
		// grounding-judge-mediated upheld rejections), not a flat 1, so
		// guard_retry_count is accurate for RCA and primary_diagnosis derivation.
		dr.IncrementSummaryCounter("guard_retry_count", guardRun.GuardRetryCount)
		dr.RecordEvent("guard_retry_scheduled", "error",
			"guard chain requested a retry",
			"The first answer violated a guard, so the system tried again.",
			withGuardDecisionInputs(map[string]any{
				"violations":      guardRun.InitialGuardResult.Violations,
				"retry_reason":    guardRun.InitialGuardResult.RetryReason,
				"contract_events": guardContractEventDetails(guardRun.InitialGuardResult.ContractEvents, "scheduled"),
			}, session, p.buildGuardContext(session)),
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	if dr != nil && !guardRetried && len(guardRun.InitialGuardResult.ContractEvents) > 0 {
		dr.RecordEvent("guard_contract_evaluated", guardContractEventStatus(guardRun.InitialGuardResult.ContractEvents),
			"guard contract violation recorded without retry",
			"The response violated a guard contract; the finding was recorded as structured RCA evidence without scheduling a retry.",
			withGuardDecisionInputs(map[string]any{
				"violations":      guardRun.InitialGuardResult.Violations,
				"contract_events": guardContractEventDetails(guardRun.InitialGuardResult.ContractEvents, "recorded"),
			}, session, p.buildGuardContext(session)),
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	if dr != nil && guardRun.RetrySuppressed {
		progress := retrypolicy.ExecutionProgressFromGuardContext(p.buildGuardContext(session))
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
		guardResults := make(map[string]trace.GuardTraceEntry)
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
			guardResults[name] = trace.GuardTraceEntry{Outcome: outcome, Reason: reason}
		}
		// Determine chain type based on guard set config.
		chainType := "full"
		if cfg.InferenceMode == InferenceStreaming {
			chainType = "stream"
		}
		trace.AnnotateGuardTrace(tr, guardResults, chainType, guardDur, guardResult.SemanticScores)
	}
}

// handleGuardExhaustion delivers the model's own content when the guard retry
// loop exhausts, and records which contract contested it.
//
// It used to choose between a typed-evidence recovery, an honest blocked
// outcome and a passthrough. Both substitution branches are now unreachable.
// The blocked branch already returned no content by operator rule (2026-06-26:
// a guard must never force a canned message). Every recovery branch was keyed
// on the task_deferral, execution_truth, live_web_evidence and output_contract
// guards, all of which were deleted, so no violation can select one. What is
// left is the F25 passthrough: fabrication safety is a generation-time shaping
// concern, not a terminal substitution.
func (p *Pipeline) handleGuardExhaustion(_ context.Context, _ *Session, _ *GuardRetryRun, result string, finalGuardResult guards.ApplyResult, guardExhaustedBlocked bool, _ *turndiag.TurnDiagnosticsRecorder) (string, bool, bool, error, bool) {
	log.Info().Strs("violations", finalGuardResult.Violations).Str("retry_reason", finalGuardResult.RetryReason).
		Int("delivered_len", len(result)).
		Msg("guard exhaustion: delivering model content instead of a canned substitution (F25)")
	return result, guardExhaustedBlocked, false, nil, false
}

// handleInitialGuardError handles a terminal error from the guard-retry loop:
// it recovers from observed tool evidence when possible, otherwise records the
// blocking contract events and signals a terminal failure (done=true). Returns
// the recovered result/turns/guardRetried/finalGuardResult on the recovery
// path. Extracted verbatim from runStandardInferenceWithTrace (~120-line cap).
func (p *Pipeline) handleInitialGuardError(ctx context.Context, session *Session, guardRun *GuardRetryRun, guardErr error, dr *turndiag.TurnDiagnosticsRecorder) (string, int, bool, guards.ApplyResult, error, bool) {
	if recovered, ok := retrypolicy.RecoveredOutcomeForTerminalInferenceError(p.buildGuardContext(session)); ok {
		guardRun.Content = recovered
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
		return recovered, guardRun.Turns, guardRun.GuardRetried, guards.ApplyResult{Content: recovered}, nil, false
	}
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
	// A turn-ceiling stop that finalized NOTHING is still not a provider failure. Classify it as a
	// turn-budget exhaustion so RCA and the operator can tell "the run ran out of allotted turns"
	// apart from "the model or provider broke", which the blanket ErrLLM wrap conflated.
	if errors.Is(guardErr, agent.ErrMaxTurns) {
		if dr != nil {
			dr.SetSummaryField("primary_diagnosis", "turn_budget_exhausted")
			dr.RecordEvent("turn_budget_exhausted", "error",
				"run stopped at the ReAct turn ceiling with no answer",
				"The run exhausted its turn budget and produced no finalizable content, so there was nothing to deliver. This is a framework turn-budget stop, not a provider failure.",
				map[string]any{"reason": guardErr.Error(), "turns": guardRun.Turns})
			p.storeTurnDiagnostics(ctx, dr)
		}
		return "", guardRun.Turns, false, guards.ApplyResult{}, core.WrapError(core.ErrTurnBudgetExhausted, "run stopped at the turn ceiling", guardErr), true
	}
	return "", 0, false, guards.ApplyResult{}, core.WrapError(core.ErrLLM, "inference failed", guardErr), true
}

// applyAllToolEvidenceProjections runs the deterministic response projections
// (count-only, reply-only literal, scheduler inventory) in
// order, each replacing the model output when its typed evidence applies.
// Extracted verbatim from runStandardInferenceWithTrace's projection cascade.
func (p *Pipeline) applyAllToolEvidenceProjections(ctx context.Context, session *Session, activeGuards *guards.GuardChain, guardRun *GuardRetryRun, result *string, finalGuardResult *guards.ApplyResult, dr *turndiag.TurnDiagnosticsRecorder) {
	if projected, ok := projectCountOnlyResultFromToolEvidence(*result, p.buildGuardContext(session)); ok && !projectionIsRawToolOutput(projected, p.buildGuardContext(session)) {
		p.applyToolEvidenceProjection(ctx, session, activeGuards, guardRun, result, finalGuardResult, dr,
			projected, "response_projected_from_tool_evidence",
			"strict output contract satisfied from tool evidence",
			"The model returned a non-conforming count answer after current-turn inspection. The runtime emitted the bare aggregate from typed tool evidence instead of leaking raw tool output.")
	}
	if projected, ok := retrypolicy.ProjectReplyOnlyLiteralResult(*result, p.buildGuardContext(session)); ok && !projectionIsRawToolOutput(projected, p.buildGuardContext(session)) {
		p.applyToolEvidenceProjection(ctx, session, activeGuards, guardRun, result, finalGuardResult, dr,
			projected, "response_projected_from_contract",
			"reply-only literal contract satisfied deterministically",
			"The model returned an empty or over-shaped answer for a reply-only literal contract. The runtime emitted the requested literal.")
	}
	if projected, ok := retrypolicy.ProjectSchedulerInventoryResultFromEvidence(*result, p.buildGuardContext(session)); ok && !projectionIsRawToolOutput(projected, p.buildGuardContext(session)) {
		p.applyToolEvidenceProjection(ctx, session, activeGuards, guardRun, result, finalGuardResult, dr,
			projected, "response_projected_from_scheduler_evidence",
			"scheduler inventory answer satisfied from observed cron evidence",
			"The model deferred scheduler investigation after observed cron inventory was already available. The runtime emitted a bounded scheduler-inventory answer from central pipeline evidence instead of retrying into more model churn.")
	}
}
