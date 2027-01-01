// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"errors"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
)

// runStandardInferenceWithTrace executes the full ReAct loop via the ToolExecutor interface.
// When tr is non-nil, guard evaluation results are annotated to the trace.
func (p *Pipeline) runStandardInferenceWithTrace(ctx context.Context, cfg Config, session *Session, msgID, turnID string, tr *trace.TraceRecorder) (*Outcome, error) {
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

	// Tag the caller (Rule 14) so inference attribution and local-model turnPriority
	// distinguish foreground user turns (core.LLMCallerPipeline) from background
	// pipeline runs such as cron and agency, which must yield to a live user turn (#445).
	ctx = core.WithLLMCaller(ctx, pipelineLLMCaller(ctx, cfg.ChannelLabel))
	// Thread model override into context for the LLM service to read.
	if cfg.ModelOverride != "" {
		ctx = core.WithModelOverride(ctx, cfg.ModelOverride)
	}
	if cfg.NoEscalate {
		ctx = core.WithNoEscalate(ctx)
	}
	if !cfg.PostTurnIngest {
		ctx = core.WithMemoryIngestDisabled(ctx)
	}

	activeGuards := p.guardsForPreset(cfg.GuardSet)

	guarded, guardDone, guardErr := p.runGuardedInference(ctx, cfg, session, policy, activeGuards, tr, dr)
	if guardDone {
		// Persist the diagnostics for a turn that FAILED, which is the case that most needs them
		// and the only one that did not have them. storeTurnDiagnostics ran after
		// "response_finalized", so a turn that died during inference recorded nothing about the
		// prompt it died on. A context-overflow rejection is exactly when an operator needs to
		// know what filled the window, and it was the one failure that wrote no assembled-prompt
		// capture at all: diagnosis then rests on argument instead of evidence.
		if guardErr != nil && !errors.Is(guardErr, llm.ErrYieldedToTurn) {
			dr.SetSummaryField("status", "failed")
			dr.RecordEvent("inference_failed", "error",
				"the turn produced no answer",
				"The system could not produce an answer for this turn.",
				map[string]any{"error": guardErr.Error()},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		return nil, guardErr
	}
	result, turns := guarded.content, guarded.turns
	finalGuardResult := guarded.finalGuardResult
	guardRetried := guarded.guardRetried
	responseRejected := guarded.responseRejected

	annotateSelectedToolSurfaceForRCA(tr, session)

	result = p.stripLeakedScaffolds(ctx, session, result, dr)

	if !p.rejectEmptyFinalResponse(ctx, result, dr) {
		return nil, core.NewError(core.ErrGuardExhausted, "standard inference rejected empty assistant content")
	}

	return p.finalizeStandardResponse(ctx, cfg, session, result, msgID, turnID, turns, guardRetried, finalGuardResult, responseRejected, tr, dr)
}

// finalizeStandardResponse persists the assistant message, updates turn
// metadata, schedules post-turn background work, and builds the Outcome.
// Extracted verbatim from runStandardInferenceWithTrace's finalize tail; the
// former `goto finalizeResponse` sites now call this directly (~500-line cap,
// ~120-line function cap).
func (p *Pipeline) finalizeStandardResponse(ctx context.Context, cfg Config, session *Session, result, msgID, turnID string, turns int, guardRetried bool, finalGuardResult guards.ApplyResult, responseRejected bool, tr *trace.TraceRecorder, dr *turndiag.TurnDiagnosticsRecorder) (*Outcome, error) {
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

	// Update turn record with inference metadata. The token totals are the sum over
	// every model attempt in the turn, as the llm layer reported them to the
	// diagnostics recorder (KOP-401: these were hard-coded to 0, so a 61k-token
	// turn read as free in the turns row and the "pipeline completed" log line).
	tokensIn, tokensOut := turnTokenTotals(dr)
	recordPromptEstimateCheck(dr)
	if _, err := p.store.ExecContext(ctx,
		`UPDATE turns SET tokens_in = ?, tokens_out = ?, model = ? WHERE id = ?`,
		tokensIn, tokensOut, "", turnID,
	); err != nil {
		p.errBus.ReportIfErr(err, "pipeline", "update_turn_metadata", errbus.SevWarning)
	}

	// Post-turn ingest (background, tracked by worker pool).
	if cfg.PostTurnIngest {
		if p.ingestor != nil {
			sess := session
			p.bgWorker.Submit("ingestTurn", func(bgCtx context.Context) {
				p.ingestor.IngestTurn(bgCtx, sess)
			})
			p.submitCompactionDigest("compactionDigest", sess)
		}
		// Post-turn embedding ingest + context checkpoint + reflection (background).
		p.PostTurnIngest(ctx, session, turnID, result)
	}

	// Post-turn work-output task capture (background): if this turn produced a
	// work product (artifact/state-change/outbound action, by OperationClass),
	// record it on the Agent Task Tracking Board as terminal Done/Failed with the
	// turn duration. Observational only — never affects the turn outcome.
	// Shortcut/cache turns never reach this path.
	turnStart := time.Now()
	if tr != nil {
		turnStart = tr.Start()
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
	params := &trace.InferenceParams{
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
		SessionID:  session.ID,
		MessageID:  msgID,
		TurnID:     turnID,
		Content:    result,
		Model:      actualModel,
		ReactTurns: turns,
		TokensIn:   tokensIn,
		TokensOut:  tokensOut,
		// Only a rejected response is not the model's: the framework no longer writes replies (2026-12-08),
		// so the framework-authored session mark is gone.
		ResponseRejected: responseRejected,
		ContentOrigin:    contentOriginFor(responseRejected),
		inferenceParams:  params,
	}, nil
}

// turnTokenTotals returns the prompt and decode tokens summed over every model
// attempt in the turn. A turn without a diagnostics recorder has no metered source.
// recordPromptEstimateCheck puts the request-size estimate next to the size the
// provider measured. The estimate counts the session messages and tool schemas
// only. It does not count the system prompt, memory or the trailing overlays.
// On loyd (2026-11-18) it read 2,114 tokens for a prompt of about 10.3k. The
// event makes that gap visible on every turn, so nobody reads the estimate as
// the real size.
func recordPromptEstimateCheck(dr *turndiag.TurnDiagnosticsRecorder) {
	if dr == nil {
		return
	}
	s := dr.SummarySnapshot()
	if s.FirstAttemptPromptTokens <= 0 {
		return
	}
	dr.RecordEvent("prompt_estimate_checked", "ok",
		"request-size estimate compared with the provider count",
		"Compared the pre-inference token estimate with the prompt tokens the provider reported for the first attempt.",
		map[string]any{
			"estimate_tokens":      s.RequestAssembledTokens,
			"actual_prompt_tokens": s.FirstAttemptPromptTokens,
			"estimate_scope":       "session messages + tool schemas; excludes system prompt, memory, overlays",
			"unestimated_tokens":   s.FirstAttemptPromptTokens - s.RequestAssembledTokens,
		})
}

func turnTokenTotals(dr *turndiag.TurnDiagnosticsRecorder) (int, int) {
	if dr == nil {
		return 0, 0
	}
	s := dr.SummarySnapshot()
	return s.PromptTokensTotal, s.DecodeTokensTotal
}

// pipelineLLMCaller returns the LLM caller tag for a pipeline run. Foreground user
// channels use core.LLMCallerPipeline so local-model turnPriority preempts background
// work; autonomous background channels (cron, agency, heartbeat, background) use their
// channel name so they yield to live user turns on single-slot local servers (#445).
func pipelineLLMCaller(ctx context.Context, channelLabel string) string {
	if existing := strings.TrimSpace(core.LLMCallerFromCtx(ctx)); existing != "" {
		return existing
	}
	switch label := strings.ToLower(strings.TrimSpace(channelLabel)); label {
	case "cron", "agency", "heartbeat", "background":
		return label
	default:
		return core.LLMCallerPipeline
	}
}

// contentOriginFor states the marker for a turn whose text the framework wrote, and nothing for a
// model answer. One function so the empty case cannot drift into a second spelling.
func contentOriginFor(frameworkAuthored bool) string {
	if frameworkAuthored {
		return ContentOriginFrameworkFailureNotice
	}
	return ""
}
