// Code organization: part of package pipeline, split from pipeline_run_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"

	"github.com/rs/zerolog/log"
)

// ── Stage 11.65: Hippocampus summary ───────────────────────────────────
//
// Produces a compact summary of the database surface (agent-owned
// tables, knowledge sources, system-table count) and writes it onto the
// session so buildAgentContext can append it as a system message after
// the memory block. The position in request assembly -- after memory, before
// inference -- was chosen to match the Rust implementation and is load-bearing:
// the summary is ambient context, so it must not displace recalled memory.
//
// No-op when the store is missing (test contexts that skip registry
// wiring) or when CompactSummary errors. Errors are logged at warn
// level and annotated on the stage span so operators can see the
// degradation; they do not fail the turn.

func (p *Pipeline) stageHippocampusSummary(ctx context.Context, pc *pipelineContext) {
	if p.store == nil {
		return
	}
	pc.tr.BeginStage(trace.StageHippocampusSummary)
	registry := db.NewHippocampusRegistry(p.store)
	summary, err := registry.CompactSummary(ctx)
	if err != nil {
		log.Warn().Err(err).Str("session", pc.session.ID).
			Msg("hippocampus summary failed; skipping injection")
		pc.tr.Annotate("hippocampus.error", err.Error())
		pc.tr.EndSpan("error")
		return
	}
	// Empty summary is the normal "no registered tables" signal. The
	// stage still closes with outcome=ok; the bytes annotation is the
	// honest signal for operators (bytes>0 means the model got an
	// ambient note; bytes==0 means it did not). This keeps the trace
	// outcome vocabulary aligned with the behavioral fitness test's
	// allowlist (ok|skipped|error|rejected|fallthrough|miss).
	pc.tr.Annotate("hippocampus.bytes", len(summary))
	if summary != "" {
		pc.session.SetHippocampusSummary(summary)
	}
	pc.tr.EndSpan("ok")
}

// ── Stage 11.75: Prepare for inference ─────────────────────────────────

func (p *Pipeline) stagePrepareInference(ctx context.Context, pc *pipelineContext) {
	pc.tr.BeginStage(trace.StagePrepareInference)

	// Configured-access grounding: when the turn asks about integration access,
	// inject the authoritative runtime facts into the model prompt so the model
	// answers truthfully in its own voice. The former ConfiguredAccessShortcut
	// emitted this snapshot verbatim, leaking model-facing scaffolding to the
	// user; the grounding now lives in the prompt and the model produces the
	// user-facing answer (capability-truth guards prevent confabulation).
	if p.grounding.ConfiguredAccess != nil {
		if summary := strings.TrimSpace(p.grounding.ConfiguredAccess.SummarizeConfiguredAccess(ctx, pc.session, pc.content)); summary != "" {
			pc.session.SetConfiguredAccessSummary(summary)
			pc.tr.Annotate("configured_access.grounding_injected", true)
		}
	}
	p.groundProductKnowledge(ctx, pc)

	p.PrepareForInference(ctx, pc.session, pc.cfg.BudgetTier, pc.policy)

	// Latency-aware context budget (#29): mark whether this turn resolved to a slow local
	// route, so the context builder caps history budget for it (uncached prefill dominates
	// local latency). Set every turn from the resolved route so a prior local turn's flag
	// never leaks onto a later cloud turn in the same session.
	pc.session.SetSlowLocalRoute(p.inferenceRouteIsLocal(ctx, pc.session.SelectedToolDefs()))

	// The turn's explicit context-budget ceiling, when its preset declares one (cron does; the
	// conversational presets deliberately do not). Set every turn for the same reason as the flag
	// above: a dedicated cron session is one-shot, but the executor's builder is reused, and a
	// ceiling that only ever gets set and never cleared would leak onto the next turn.
	budgetCap := 0
	if pc.cfg.BudgetTierIsCeiling {
		budgetCap = pc.cfg.ResolveBudget()
	}
	pc.session.SetContextBudgetCap(budgetCap)

	// Whether skills can be dispatched at all on this surface, so the prompt advertises only what
	// this surface can do. SkillFirstEnabled is the one fact; the prompt used to derive its own
	// answer from the skill inventory and reach the opposite conclusion on every surface except
	// PresetChannel. Set every turn, like the flag above, so a preset's answer never leaks across.
	pc.session.SetSkillsDispatchable(pc.cfg.SkillFirstEnabled)

	// Annotate stable routing config. The actual routing winner/candidates
	// are emitted later at the real selection site inside llm.Service
	// using the final llm.Request, not a synthetic user-only request.
	{
		if pc.cfg.ModelOverride != "" {
			trace.AnnotateRoutingTrace(pc.tr, nil, pc.cfg.ModelOverride, 0.0, "override")
			pc.tr.Annotate(trace.TraceNSInference+".routing.trace_source", "model_override")
		}

		if p.llmSvc != nil && p.llmSvc.Router() != nil {
			w := p.llmSvc.Router().GetRoutingWeights()
			trace.AnnotateRoutingWeightsTrace(pc.tr, map[string]float64{
				"efficacy":     w.Efficacy,
				"cost":         w.Cost,
				"availability": w.Availability,
				"locality":     w.Locality,
				"confidence":   w.Confidence,
				"speed":        w.Speed,
			})
		}
	}
	pc.tr.EndSpan("ok")

	// Thread delegation result into inference context (Rust parity H8).
	if pc.delegationResult != "" {
		pc.session.AddSystemMessage(buildDelegationReportingContract(pc.delegationResult))
		pc.tr.Annotate("delegation_reporting_contract", true)
		pc.dr.RecordEvent("delegation_reporting_contract_applied", "ok",
			"delegated work was threaded into inference with evidence-reporting requirements",
			"The system instructed the final answer to report delegated results with evidence and gaps, not as unsupported claims.",
			map[string]any{
				"delegation_result_len":   len(pc.delegationResult),
				"requires_evidence":       true,
				"requires_gap_report":     true,
				"operator_reports_final":  true,
				"subagent_direct_to_user": false,
			},
		)
	}
}

// recordContextSnapshot persists the per-turn context-budget breakdown to context_snapshots
// (#5). The Go pipeline never wrote this table — a port gap (the prod rows stop at the Rust-era
// 2026-04-06) that left memory-analytics, efficiency attribution, and the profile memory-rate
// blind: retrieval_hits read 0 despite real retrievals because RetrievalQualityAvg counts
// snapshots with memory_tokens>0 over a recent window and there were none. It is a single short
// INSERT tagged as a diagnostics writer so it yields to critical writers under the DB-access
// fairness gate and never holds the serialized writer. Best-effort: a failure is logged, not fatal.
func (p *Pipeline) recordContextSnapshot(ctx context.Context, pc *pipelineContext) {
	a, ok := pc.session.AssembledContext()
	if !ok {
		return // no request was assembled, so there is no breakdown to record
	}
	trace.AnnotateContextBudgetTrace(pc.tr, a.Budget, a.SystemTokens, a.ToolTokens, a.MemoryTokens, a.HistoryTokens)
	if p.store == nil || strings.TrimSpace(pc.turnID) == "" {
		return
	}
	model := strings.TrimSpace(pc.cfg.ModelOverride)
	if model == "" && p.llmSvc != nil {
		model = p.llmSvc.Primary()
	}
	// complexity_level is the L0-L3 budget tier (the schema CHECK-constrains it to that set).
	levels := [4]string{"L0", "L1", "L2", "L3"}
	tier := pc.cfg.BudgetTier
	if tier < 0 {
		tier = 0
	} else if tier > 3 {
		tier = 3
	}
	wctx := core.WithDBWriter(ctx, core.DBWriterDiagnostics)
	if _, err := p.store.ExecContext(wctx,
		`INSERT INTO context_snapshots
		   (turn_id, complexity_level, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, model)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		pc.turnID, levels[tier], a.Budget, a.SystemTokens, a.MemoryTokens, a.HistoryTokens, a.HistoryDepth, model,
	); err != nil {
		p.errBus.ReportIfErr(err, "pipeline", "record_context_snapshot", errbus.SevWarning)
	}
}

// ── Stage 12: Inference ────────────────────────────────────────────────

func (p *Pipeline) stageInference(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginStage(trace.StageInference)
	ctx = llm.WithRoutingTracer(ctx, pc.tr)
	ctx = WithDiagnosticsRecorder(ctx, pc.dr)
	ctx = WithTurnEnvelopePolicy(ctx, pc.policy)
	p.dashNotify("stream_start", map[string]string{
		"session_id": pc.session.ID, "agent_id": pc.input.AgentID,
	})
	// Milestone 1: record the exact retrieval artifact reaching the model so
	// standard and streaming runs can be compared trace-to-trace.
	trace.AnnotateRetrievalArtifact(pc.tr,
		trace.BuildRetrievalArtifact(pc.session.MemoryContext(), pc.session.MemoryIndex()),
	)
	var outcome *Outcome
	var err error
	pc.session.ResetAssembledContext()
	switch pc.cfg.InferenceMode {
	case InferenceStandard:
		outcome, err = p.runStandardInferenceWithTrace(ctx, pc.cfg, pc.session, pc.msgID, pc.turnID, pc.tr)
	case InferenceStreaming:
		outcome, err = p.prepareStreamInference(ctx, pc.cfg, pc.session, pc.msgID)
	default:
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "unknown inference mode")
	}
	// After the build, from the builder's own counts, so the snapshot shows the request that
	// shipped. A failed turn still records the request it assembled.
	p.recordContextSnapshot(ctx, pc)
	if err != nil {
		stageDetail := formatInferenceFailureDetail(ctx, err, pc.dr)
		pc.tr.Annotate("error", err.Error())
		if dl, ok := ctx.Deadline(); ok {
			pc.tr.Annotate("deadline_at", dl.UTC().Format(time.RFC3339))
		}
		pc.dr.SetSummaryField("session_id", pc.session.ID)
		pc.dr.SetSummaryField("turn_id", pc.turnID)
		if errors.Is(err, llm.ErrYieldedToTurn) {
			pc.tr.EndSpanWithOutput("deferred", stageDetail)
			pc.dr.SetSummaryField("status", turndiag.StatusOK)
			pc.dr.RecordEvent("turn_deferred_interactive", "info",
				"background turn deferred to interactive local turn",
				"Local model priority yielded this background turn to an active or cooling-down interactive user turn.",
				map[string]any{"error": err.Error()},
			)
			summary, events := pc.dr.Finish(turndiag.StatusOK)
			p.storeTurnTrace(ctx, pc, nil)
			p.storeTurnDiagnostics(ctx, pc.dr)
			terminal := NewTerminalFailure(err, summary, events)
			return nil, terminal
		}
		pc.tr.EndSpanWithOutput("error", stageDetail)
		pc.dr.SetSummaryField("status", turndiag.StatusDegraded)
		pc.dr.RecordEvent("turn_failed", turndiag.StatusError,
			"inference stage failed",
			"The system could not complete this turn cleanly.",
			map[string]any{"error": err.Error()},
		)
		preSummary := pc.dr.SummarySnapshot()
		for _, rec := range TerminalFailureRecommendations(err, preSummary) {
			pc.dr.AddRecommendation(rec)
		}
		summary, events := pc.dr.Finish(turndiag.StatusDegraded)
		p.storeTurnTrace(ctx, pc, nil)
		p.storeTurnDiagnostics(ctx, pc.dr)
		terminal := NewTerminalFailure(err, summary, events)
		p.persistTerminalFailureMessage(ctx, pc, terminal)
		return nil, terminal
	}
	if outcome != nil && outcome.TurnID == "" {
		outcome.TurnID = pc.turnID
	}
	if outcome != nil && outcome.Stream {
		outcome.streamDiagnostics = pc.dr
	}
	pc.tr.EndSpan("ok")
	return outcome, nil
}

func (p *Pipeline) persistTerminalFailureMessage(ctx context.Context, pc *pipelineContext, err error) {
	if p == nil || p.store == nil || pc == nil || pc.session == nil || err == nil {
		return
	}
	content := strings.TrimSpace(UserVisibleFailureMessage(err))
	if content == "" {
		return
	}
	topicTag := p.deriveTopicTag(pc.session, content)
	if _, storeErr := p.persistAssistantMessage(ctx, pc.session, content, topicTag); storeErr != nil {
		p.recordAssistantPersistFailed(ctx, pc.dr, pc.session, content, storeErr)
		return
	}
	pc.session.AddAssistantMessageWithTopic(content, nil, topicTag)
}

// ── Stage 12.5: Post-inference ─────────────────────────────────────────

func (p *Pipeline) stagePostInference(ctx context.Context, pc *pipelineContext, outcome *Outcome) {
	// Empty response guard.
	if outcome != nil && strings.TrimSpace(outcome.Content) == "" {
		log.Warn().Str("session", pc.session.ID).Msg("pipeline produced empty content")
	}

	p.storeTurnTrace(ctx, pc, outcome)
	pc.dr.SetSummaryField("session_id", pc.session.ID)
	pc.dr.SetSummaryField("turn_id", pc.turnID)
	pc.dr.SetSummaryField("channel", pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)

	// Mark task completed. Idempotent with the deferred finalizeTurn, which also ends the task.
	p.endTurnTask(pc, nil)
}

// formatInferenceFailureDetail builds a concise, self-diagnosable stage output string
// for failed inference spans (KOP-55) so Observability -> Errors & Logs displays
// provider/model/attempt, deadline, and error instead of "no stage detail recorded".
func formatInferenceFailureDetail(ctx context.Context, err error, dr *turndiag.TurnDiagnosticsRecorder) string {
	var parts []string
	if dr != nil {
		snap := dr.SummarySnapshot()
		if snap.FinalProvider != "" {
			if snap.FinalModel != "" {
				parts = append(parts, fmt.Sprintf("route=%s/%s", snap.FinalProvider, snap.FinalModel))
			} else {
				parts = append(parts, fmt.Sprintf("provider=%s", snap.FinalProvider))
			}
		}
		if snap.InferenceAttempts > 0 {
			parts = append(parts, fmt.Sprintf("attempts=%d", snap.InferenceAttempts))
		}
		if snap.PrimaryDiagnosis != "" {
			parts = append(parts, fmt.Sprintf("diagnosis=%s", snap.PrimaryDiagnosis))
		}
	}
	if dl, ok := ctx.Deadline(); ok {
		parts = append(parts, fmt.Sprintf("deadline=%s", dl.UTC().Format(time.RFC3339)))
	}
	if err != nil {
		parts = append(parts, "error="+strings.TrimSpace(err.Error()))
	}
	return strings.Join(parts, " | ")
}
