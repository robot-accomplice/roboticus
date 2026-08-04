// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"errors"
	"strings"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/llm"

	"github.com/rs/zerolog/log"
)

// applyToolEvidenceProjection installs a deterministically projected response
// over the model output, re-applies the guard chain, and records a projection
// event. Mutates result/finalGuardResult/guardRun in place via pointers so the
// four projection call sites in runStandardInferenceWithTrace collapse to one
// shared implementation (verbatim behavior; ~120-line function cap).
func (p *Pipeline) applyToolEvidenceProjection(ctx context.Context, session *Session, activeGuards *GuardChain, guardRun *GuardRetryRun, result *string, finalGuardResult *ApplyResult, dr *TurnDiagnosticsRecorder, projected, event, summary, narrative string) {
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
func (p *Pipeline) recordPreInferenceDiagnostics(ctx context.Context, session *Session, cfg Config, policy TurnEnvelopePolicy, turnID string, dr *TurnDiagnosticsRecorder) context.Context {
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
		pressure := classifyContextPressure(assembledApproxTokens, toolCount)
		dr.SetSummaryField("turn_id", turnID)
		dr.SetSummaryField("session_id", session.ID)
		dr.SetSummaryField("channel", cfg.ChannelLabel)
		dr.SetSummaryField("request_messages", msgCount)
		// Rule 14: persist a BOUNDED capture of the assembled prompt (the ordered
		// messages array actually sent to the LLM) alongside the bare count, so a
		// stale-line "history bleed" can be byte-proven from recorded state. Reuses
		// this existing per-turn diagnostics write (no new lock/long write).
		dr.SetSummaryField("request_messages_json", captureAssembledPrompt(messages))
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
				"messages":            msgCount,
				"tools":               toolCount,
				"tool_names":          toolNames,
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
	return ctx
}

// recordGuardOutcomeDiagnostics emits the guard-retry/contract/suppression
// diagnostic events, logs the guard-chain evaluation, and builds the per-guard
// dashboard trace. Extracted verbatim from runStandardInferenceWithTrace's
// guard-chain tail; reads guard state only, never mutating the response
// (~120-line function cap).
func (p *Pipeline) recordGuardOutcomeDiagnostics(ctx context.Context, session *Session, cfg Config, tr *TraceRecorder, dr *TurnDiagnosticsRecorder, guardRun GuardRetryRun, guardResult ApplyResult, guardRetried bool, activeGuards *GuardChain, guardStart time.Time) {
	// A turn-ceiling stop is recorded WHETHER OR NOT a guard retried, because the two facts are
	// unrelated. This block used to be nested inside `if guardRetried`, which meant the PRIMARY case
	// -- a run that exhausts its turn budget on the first attempt with no guard ever firing -- wrote
	// neither the event nor the diagnosis. A partial answer salvaged at the ceiling was recorded in
	// RCA as an ordinary successful turn: precisely the outcome the comment below claims to prevent,
	// wearing an accurate-sounding description of a code path that could not run. (#338)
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

// handleGuardExhaustion applies fail-closed guard-exhaustion handling: it
// recovers a grounded answer from typed evidence, records a blocked outcome, or
// signals a terminal failure. Returns done=true with a non-nil err only when
// the turn must fail. Extracted verbatim from runStandardInferenceWithTrace
// (~120-line function cap).
func (p *Pipeline) handleGuardExhaustion(ctx context.Context, session *Session, guardRun *GuardRetryRun, result string, finalGuardResult ApplyResult, guardExhaustedBlocked bool, dr *TurnDiagnosticsRecorder) (string, bool, bool, error, bool) {
	guardCtx := p.buildGuardContext(session)
	previous := result
	// A recovery must not ship machine noise: if the projected recovery is raw
	// tool output (browser snapshot, transport, [ref=eN]), decline it and fall
	// through to the honest blocked path rather than shipping a degenerate answer
	// over the withheld one (audit Group C, 2026-06-17).
	content, kind := deliverGuardExhaustionOutcome(finalGuardResult, guardCtx)
	switch kind {
	case guardExhaustionRecovered:
		recovered := content
		result = recovered
		guardRun.Content = recovered
		if dr != nil {
			dr.RecordEvent("guard_exhaustion_recovered_outcome", "ok",
				"inspection/reporting answer recovered after bounded guard retries",
				"The model exhausted retries on the final reporting shape, but the runtime already had concrete inspection evidence and emitted a grounded recovery answer instead of surfacing an internal error.",
				map[string]any{
					"violations":         finalGuardResult.Violations,
					"retry_reason":       finalGuardResult.RetryReason,
					"inspection_roots":   guardCtx.InspectionRoots,
					"recovered_head":     diagSnippet(recovered, 200),
					"recovered_len":      len(recovered),
					"previous_head":      diagSnippet(previous, 200),
					"selection_diverged": strings.TrimSpace(recovered) != strings.TrimSpace(previous),
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
	case guardExhaustionBlocked:
		blocked := content
		result = blocked
		guardRun.Content = blocked
		guardExhaustedBlocked = true
		// RCA (Rule 14): make the withhold visible in the INFO journal — which check
		// withheld the answer and a head of what was suppressed — so a "held this
		// back" non-answer is traceable to its trigger instead of being undiagnosable.
		log.Info().Strs("violations", finalGuardResult.Violations).Str("retry_reason", finalGuardResult.RetryReason).
			Int("withheld_len", len(previous)).Str("withheld_head", diagSnippet(previous, 200)).
			Msg("guard exhaustion: model content WITHHELD, replaced by a blocked outcome (guard retry path)")
		if dr != nil {
			// A guard-exhaustion-blocked turn is a diagnosable outcome, but
			// primary_diagnosis is otherwise derived only from retry counters
			// (guard/verifier/replay). The RCA turn 696abbc9 had guard_retry_count=0,
			// so it derived to an empty diagnosis. Set an explicit diagnosis here so
			// every blocked-exhaustion turn is greppable regardless of the counters.
			dr.SetSummaryField("primary_diagnosis", "guard_exhaustion_blocked")
			blockedSummary, blockedNarrative, blockedDetails := guardExhaustionBlockedDiagnostics(finalGuardResult, guardCtx)
			// Record the blocked replacement AND the withheld model content, so a
			// "wrongly blocked a correct answer" RCA can see what was suppressed
			// (audit Group E6, 2026-06-17).
			blockedDetails["blocked_head"] = diagSnippet(blocked, 200)
			blockedDetails["withheld_head"] = diagSnippet(previous, 200)
			dr.RecordEvent("guard_exhaustion_blocked_outcome", "error",
				blockedSummary,
				blockedNarrative,
				blockedDetails,
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
	default:
		// F25 (operator: no canned messages): no grounded recovery and no specific
		// honest blocker — DELIVER the model's content rather than withhold it behind
		// a canned non-answer or a terminal error. result is the model's content here
		// (neither branch above reassigned it). Genuine fabrication safety is a
		// generation-time SHAPING concern, not a terminal canned/error substitution.
		log.Info().Strs("violations", finalGuardResult.Violations).Str("retry_reason", finalGuardResult.RetryReason).
			Int("delivered_len", len(result)).
			Msg("guard exhaustion: delivering model content instead of a canned substitution (F25)")
	}
	// A recovered or blocked outcome ships framework-authored content (a typed-evidence
	// projection or honest blocker), not the model's evaluable answer. Tag it so the
	// exercise scorecard does not score framework prose as model quality. The default
	// (F25 passthrough) ships the model's own content, so it is NOT rejected.
	responseRejected := kind != guardExhaustionNone
	return result, guardExhaustedBlocked, responseRejected, nil, false
}

// handleInitialGuardError handles a terminal error from the guard-retry loop:
// it recovers from observed tool evidence when possible, otherwise records the
// blocking contract events and signals a terminal failure (done=true). Returns
// the recovered result/turns/guardRetried/finalGuardResult on the recovery
// path. Extracted verbatim from runStandardInferenceWithTrace (~120-line cap).
func (p *Pipeline) handleInitialGuardError(ctx context.Context, session *Session, guardRun *GuardRetryRun, guardErr error, dr *TurnDiagnosticsRecorder) (string, int, bool, ApplyResult, error, bool) {
	if recovered, ok := recoveredOutcomeForTerminalInferenceError(p.buildGuardContext(session)); ok {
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
		return recovered, guardRun.Turns, guardRun.GuardRetried, ApplyResult{Content: recovered}, nil, false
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
		return "", guardRun.Turns, false, ApplyResult{}, core.WrapError(core.ErrTurnBudgetExhausted, "run stopped at the turn ceiling", guardErr), true
	}
	return "", 0, false, ApplyResult{}, core.WrapError(core.ErrLLM, "inference failed", guardErr), true
}

// applyAllToolEvidenceProjections runs the deterministic response projections
// (count-only, reply-only literal, inspection listing, scheduler inventory) in
// order, each replacing the model output when its typed evidence applies.
// Extracted verbatim from runStandardInferenceWithTrace's projection cascade.
func (p *Pipeline) applyAllToolEvidenceProjections(ctx context.Context, session *Session, activeGuards *GuardChain, guardRun *GuardRetryRun, result *string, finalGuardResult *ApplyResult, dr *TurnDiagnosticsRecorder) {
	if projected, ok := projectCountOnlyResultFromToolEvidence(*result, p.buildGuardContext(session)); ok && !projectionIsRawToolOutput(projected, p.buildGuardContext(session)) {
		p.applyToolEvidenceProjection(ctx, session, activeGuards, guardRun, result, finalGuardResult, dr,
			projected, "response_projected_from_tool_evidence",
			"strict output contract satisfied from tool evidence",
			"The model returned a non-conforming count answer after current-turn inspection. The runtime emitted the bare aggregate from typed tool evidence instead of leaking raw tool output.")
	}
	if projected, ok := projectReplyOnlyLiteralResult(*result, p.buildGuardContext(session)); ok && !projectionIsRawToolOutput(projected, p.buildGuardContext(session)) {
		p.applyToolEvidenceProjection(ctx, session, activeGuards, guardRun, result, finalGuardResult, dr,
			projected, "response_projected_from_contract",
			"reply-only literal contract satisfied deterministically",
			"The model returned an empty or over-shaped answer for a reply-only literal contract. The runtime emitted the requested literal.")
	}
	if projected, ok := projectInspectionListingResultFromToolEvidence(*result, p.buildGuardContext(session)); ok && !projectionIsRawToolOutput(projected, p.buildGuardContext(session)) {
		p.applyToolEvidenceProjection(ctx, session, activeGuards, guardRun, result, finalGuardResult, dr,
			projected, "response_projected_from_tool_evidence",
			"inspection listing satisfied from tool evidence",
			"The model omitted concrete observed entries after current-turn inspection. The runtime emitted representative entries from typed tool evidence instead of preserving meta-prose.")
	}
	if projected, ok := projectSchedulerInventoryResultFromEvidence(*result, p.buildGuardContext(session)); ok && !projectionIsRawToolOutput(projected, p.buildGuardContext(session)) {
		p.applyToolEvidenceProjection(ctx, session, activeGuards, guardRun, result, finalGuardResult, dr,
			projected, "response_projected_from_scheduler_evidence",
			"scheduler inventory answer satisfied from observed cron evidence",
			"The model deferred scheduler investigation after observed cron inventory was already available. The runtime emitted a bounded scheduler-inventory answer from central pipeline evidence instead of retrying into more model churn.")
	}
}
