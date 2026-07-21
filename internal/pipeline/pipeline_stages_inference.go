// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"errors"
	"roboticus/internal/agent"
	"roboticus/internal/core"
	"strings"
	"time"
)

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
	ctx = p.recordPreInferenceDiagnostics(ctx, session, cfg, policy, turnID, dr)
	annotateSelectedToolSurfaceForRCA(tr, session)

	// Tag the caller (Rule 14) so a normal pipeline-turn inference failure is
	// attributed to "pipeline" rather than recorded as an untagged-caller stack.
	ctx = core.WithLLMCaller(ctx, "pipeline")
	// Thread model override into context for the LLM service to read.
	if cfg.ModelOverride != "" {
		ctx = core.WithModelOverride(ctx, cfg.ModelOverride)
	}
	if cfg.NoEscalate {
		ctx = core.WithNoEscalate(ctx)
	}

	var result string
	var turns int
	var responseRejected bool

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
		// On a slow local route, NO guard re-runs: each retry re-runs the model on a
		// single-slot CPU-bound host, serializing behind one slot and compounding into
		// a multi-minute wedge that saturates the model and trips the breaker (F28).
		// All-in-on-shaping makes this safe: exhaustion (here, the first attempt)
		// delivers the model's content rather than a canned substitution, so capping
		// re-runs to zero costs no answer, only the doomed slow re-runs.
		if p.inferenceRouteIsLocal(ctx) {
			liveRetryPolicy.MaxRetries = 0
		}
		liveRetryPolicy.ErrorOnExhaust = false
		guardRun, guardErr := retryWithGuardsDetailed(ctx, p.executor, session, activeGuards, liveRetryPolicy, func() *GuardContext {
			return p.buildGuardContext(session)
		}, guardRetryDecisionWithCostCeiling(dr), p.groundingJudgeForgiveFunc(ctx, dr),
			func() bool { return p.widenEnvelopeForToolNotSelected(ctx, session, policy, dr) })
		if guardErr != nil {
			// Yield-resume: a suspended turn must propagate the sentinel untouched. It is not a
			// terminal inference error, so it must NOT be routed through handleInitialGuardError
			// (which could "recover" a partial answer from prior tool evidence and emit it instead
			// of parking the turn). RunPipeline maps this to a parked outcome.
			if errors.Is(guardErr, agent.ErrTurnSuspended) {
				return nil, guardErr
			}
			var initErr error
			var initDone bool
			result, turns, guardRetried, finalGuardResult, initErr, initDone = p.handleInitialGuardError(ctx, session, &guardRun, guardErr, dr)
			if initDone {
				return nil, initErr
			}
		} else {
			finalGuardResult = guardRun.FinalGuardResult
			result = guardRun.Content
			turns = guardRun.Turns
			guardRetried = guardRun.GuardRetried
		}
		guardResult := guardRun.InitialGuardResult
		p.applyAllToolEvidenceProjections(ctx, session, activeGuards, &guardRun, &result, &finalGuardResult, dr)
		if guardRetried && finalGuardResult.RetryRequested &&
			guardExhaustionMustFailClosed(finalGuardResult.Violations) {
			var exhErr error
			var exhDone bool
			result, guardExhaustedBlocked, responseRejected, exhErr, exhDone = p.handleGuardExhaustion(ctx, session, &guardRun, result, finalGuardResult, guardExhaustedBlocked, dr)
			if exhDone {
				return nil, exhErr
			}
		}
		p.recordGuardOutcomeDiagnostics(ctx, session, cfg, tr, dr, guardRun, guardResult, guardRetried, activeGuards, guardStart)
	}
	annotateSelectedToolSurfaceForRCA(tr, session)

	// Lightweight verifier pass: if the answer ignores clear evidence gaps,
	// contradictions, or multi-part coverage, request one revision before we
	// persist the assistant message.
	var verifierOutcome *Outcome
	var verifierErr error
	var verifierDone bool
	result, finalGuardResult, turns, verifierOutcome, verifierErr, verifierDone = p.runVerifierPass(ctx, cfg, session, policy, result, msgID, turnID, turns, guardRetried, guardExhaustedBlocked, finalGuardResult, activeGuards, tr, dr)
	if verifierDone {
		return verifierOutcome, verifierErr
	}

	// Framework memory scaffolding (the "[Memory Index ...]" handle and the raw
	// recalled-record lines it lists) is CONTEXT for the model, never the answer.
	// Strip a leaked leading scaffold block (DEFECT 1, preserving any genuine
	// answer authored after it); if the content is substantially a raw
	// recalled-record dump (DEFECT 2), blank it so the empty-final-response
	// handling below treats it as the non-answer it is, rather than persisting
	// and delivering internal turn-metadata as the reply.
	// Provenance-first scaffold strip (RCA CC-2): match the answer against the ACTUAL scaffold
	// injected this turn, so a reshaped/repositioned echo is caught wherever it appears — not
	// only as a leading "[Memory Index" block. The legacy sanitize* filters below stay as a
	// secondary pass (paraphrase case). Reuses the same diagnostic event names so RCA queries
	// and the soak leak-monitor keep working.
	if provCleaned, isDump := stripScaffoldByProvenance(result, scaffoldProvenanceStrings(session)); isDump {
		if dr != nil {
			dr.RecordEvent("memory_scaffold_dump_rejected", "warning",
				"framework scaffold echo rejected as a non-answer (provenance match)",
				"The final assistant content reproduced the framework scaffold injected this turn (memory/executive context echoed as the reply, matched by provenance rather than by a rendered prefix); it was treated as a non-answer so the standard empty-response recovery applies.",
				map[string]any{"original_head": diagSnippet(result, 200), "original_len": len(result)},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = ""
	} else if provCleaned != result {
		if dr != nil {
			dr.RecordEvent("memory_scaffold_prefix_stripped", "warning",
				"leaked framework scaffold stripped from the answer (provenance match)",
				"A genuine answer carried leaked framework-scaffold lines (matched against the scaffold injected this turn); the scaffold lines were removed and the authored answer preserved (answer fidelity).",
				map[string]any{"stripped_len": len(result) - len(provCleaned)},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = provCleaned
	}

	if cleaned, isDump := sanitizeFrameworkMemoryScaffold(result); isDump {
		if dr != nil {
			dr.RecordEvent("memory_scaffold_dump_rejected", "warning",
				"raw recalled-record dump rejected as a non-answer",
				"The final assistant content was substantially a raw memory-index / recalled-record dump (framework context echoed as the reply); it was treated as a non-answer so the standard empty-response recovery applies instead of delivering the dump.",
				map[string]any{"original_head": diagSnippet(result, 200), "original_len": len(result)},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = ""
	} else if cleaned != result {
		if dr != nil {
			dr.RecordEvent("memory_scaffold_prefix_stripped", "warning",
				"leaked memory-index scaffold prefix stripped from the answer",
				"A genuine answer carried a leaked '[Memory Index ...]' framework scaffold prefix; the scaffold block was removed and the authored answer preserved (answer fidelity).",
				map[string]any{"stripped_len": len(result) - len(cleaned)},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = cleaned
	}

	// The TOTOF continuation artifact (the TASK / AUTHORITATIVE OBSERVED RESULTS /
	// FINALIZATION INSTRUCTION turn scaffold) is also context for the model, never
	// the answer. A weak model echoes it instead of synthesizing; strip a single
	// leaked header (preserving authored synthesis) or blank a full multi-section
	// echo so the synthesize-from-observation recovery below delivers a clean reply.
	if cleaned, isLeak := sanitizeContinuationArtifactScaffold(result); isLeak {
		if dr != nil {
			dr.RecordEvent("totof_scaffold_dump_rejected", "warning",
				"TOTOF continuation-artifact echo rejected as a non-answer",
				"The final assistant content was a full echo of the framework's TOTOF turn scaffold (TASK / AUTHORITATIVE OBSERVED RESULTS / FINALIZATION INSTRUCTION) rather than a synthesized answer; it was treated as a non-answer so the observation-recovery below delivers a clean reply instead of the scaffold.",
				map[string]any{"original_head": diagSnippet(result, 200), "original_len": len(result)},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = ""
	} else if cleaned != result {
		if dr != nil {
			dr.RecordEvent("totof_scaffold_prefix_stripped", "warning",
				"leaked TOTOF scaffold header stripped from the answer",
				"A genuine answer carried a leaked TOTOF section header (e.g. 'FINALIZATION INSTRUCTION'); the header line was removed and the authored answer preserved (answer fidelity).",
				map[string]any{"stripped_len": len(result) - len(cleaned)},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		result = cleaned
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

	return p.finalizeStandardResponse(ctx, cfg, session, result, msgID, turnID, turns, guardRetried, finalGuardResult, responseRejected, tr, dr)
}

// finalizeStandardResponse persists the assistant message, updates turn
// metadata, schedules post-turn background work, and builds the Outcome.
// Extracted verbatim from runStandardInferenceWithTrace's finalize tail; the
// former `goto finalizeResponse` sites now call this directly (~500-line cap,
// ~120-line function cap).
func (p *Pipeline) finalizeStandardResponse(ctx context.Context, cfg Config, session *Session, result, msgID, turnID string, turns int, guardRetried bool, finalGuardResult ApplyResult, responseRejected bool, tr *TraceRecorder, dr *TurnDiagnosticsRecorder) (*Outcome, error) {
	// Store assistant response with topic tag (matching Rust: append_message_with_topic).
	// Route through the single persist seam (non-cancellable ctx so a disconnect
	// can't drop it). On failure, RECORD LOUDLY (assistant_persist_failed
	// diagnostic) but still DELIVER the answer — failing the turn here would
	// discard a correct answer the user is owed, the opposite of answer fidelity.
	// The user-message INSERT aborts the turn pre-work; this is post-work, so the
	// failure is surfaced in the trail, not used to throw the answer away
	// (audit Group A, 2026-06-17; replaces the prior silent log-and-continue).
	topicTag := p.deriveTopicTag(session, result)
	if _, storeErr := p.persistAssistantMessage(ctx, session, result, topicTag); storeErr != nil {
		p.recordAssistantPersistFailed(ctx, dr, session, result, storeErr)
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
		p.submitCompactionDigest("compactionDigest", sess)
	}

	// Post-turn embedding ingest + context checkpoint (background).
	p.PostTurnIngest(ctx, session, turnID, result)

	// Post-turn work-output task capture (background): if this turn produced a
	// work product (artifact/state-change/outbound action, by OperationClass),
	// record it on the Agent Task Tracking Board as terminal Done/Failed with the
	// turn duration. Observational only — never affects the turn outcome.
	// Shortcut/cache turns never reach this path.
	turnStart := time.Now()
	if tr != nil {
		turnStart = tr.start
	}
	p.maybeCaptureWorkOutputTask(session, result, turnStart)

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
				"selected_head":    diagSnippet(result, 200),
				"selected_len":     len(result),
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}

	return &Outcome{
		SessionID:        session.ID,
		MessageID:        msgID,
		TurnID:           turnID,
		Content:          result,
		Model:            actualModel,
		ReactTurns:       turns,
		ResponseRejected: responseRejected,
		inferenceParams:  params,
	}, nil
}
