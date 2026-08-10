// Code organization: part of package pipeline, split from pipeline.go (~500-line cap).
package pipeline

import (
	"context"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// guardOutcome applies the guard chain to an outcome if guards are configured.
// This ensures skill, shortcut, and all other early-return paths are filtered.
// Uses full context when a session is available for contextual guard evaluation.
func (p *Pipeline) guardOutcome(pc *pipelineContext, outcome *Outcome) *Outcome {
	if pc == nil || outcome == nil {
		return outcome
	}
	guards := p.guardsForPreset(pc.cfg.GuardSet)
	if guards == nil {
		return outcome
	}
	before := outcome.Content
	guardCtx := p.buildGuardContext(pc.session)
	res := guards.ApplyFullWithContext(before, guardCtx)
	outcome.Content = res.Content
	if res.Content != before {
		// Rule-14 (answer-fidelity): a guard altering a direct-path answer is the
		// critical degradation point — a wrongly-fired guard can overwrite a
		// CORRECT model answer. Record it so the overwrite is provable from
		// recorded state instead of silently shipping a degraded reply.
		recordGuardContentRewrite(pc.dr, before, res)
	}
	return outcome
}

// recordGuardContentRewrite records, in queryable per-turn diagnostics, that the
// guard chain REWROTE a direct-path response — capturing the content_head before
// and after plus which guards fired, so a guard-overwrite of a correct model
// answer is provable from recorded state (the answer-fidelity defect class).
// dr is nil-safe.
func recordGuardContentRewrite(dr *TurnDiagnosticsRecorder, before string, res ApplyResult) {
	if dr == nil {
		return
	}
	dr.RecordEvent("guard_content_rewrite", "ok",
		"the guard chain rewrote the response on a direct path",
		"A configured guard altered the answer before delivery; compare content_head_before/after to confirm a correct answer was not degraded.",
		map[string]any{
			"content_head_before": diagSnippet(before, 200),
			"content_head_after":  diagSnippet(res.Content, 200),
			"violations":          res.Violations,
			"blocked":             res.Blocked,
		},
	)
}

// buildGuardContext creates a GuardContext from the current session state.
func (p *Pipeline) buildGuardContext(session *Session) *GuardContext {
	if session == nil {
		return nil
	}

	ctx := &GuardContext{
		AgentName:               session.AgentName,
		Autonomous:              session.Autonomous(),
		DestinationRoot:         session.DestinationTargetRoot(),
		InspectionRoots:         session.InspectionTargetRoots(),
		MemoryContext:           session.MemoryContext(),
		MemoryIndex:             session.MemoryIndex(),
		RequiredActionEvidence:  session.RequiredActionEvidence(),
		ConfiguredAccessSummary: session.ConfiguredAccessSummary(),
	}
	ctx.semanticScorer = p.guardSemantic
	ctx.intentClassifier = p.intentSemantic

	for _, def := range session.SelectedToolDefs() {
		if name := strings.TrimSpace(def.Function.Name); name != "" {
			ctx.SelectedToolNames = append(ctx.SelectedToolNames, name)
		}
	}

	// FullToolNames is the FULL reachable surface this turn: the selected band
	// plus the catalog tools the model can load on demand via request_tools. It
	// grounds capability/authority-denial truth against the agent's real
	// capability, so a per-turn lightweight band is never reported as a permanent
	// boundary (Defect B).
	ctx.FullToolNames = append(ctx.FullToolNames, ctx.SelectedToolNames...)
	for _, name := range session.CatalogToolNames() {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			ctx.FullToolNames = append(ctx.FullToolNames, trimmed)
		}
	}
	ctx.FullToolNames = dedupeStringsPreserveOrder(ctx.FullToolNames)

	if intent := strings.TrimSpace(session.TaskIntent()); intent != "" {
		ctx.Intents = append(ctx.Intents, intent)
	}
	if action := strings.TrimSpace(session.TaskPlannedAction()); action == "delegate_to_specialist" || action == "compose_subagent" {
		ctx.Intents = append(ctx.Intents, "delegation")
	}

	// Extract user prompt (last user message) and preserve temporal atomicity for
	// cross-turn guards: previous/prior assistant history must exclude assistant
	// content already emitted inside the current turn, while current-turn tool
	// results remain visible for truth/execution guards.
	msgs := session.Messages()
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUserIdx = i
			ctx.OriginalUserPrompt = msgs[i].Content
			ctx.UserPrompt = EffectiveTurnPolicyContent(msgs[i].Content, session)
			break
		}
	}

	priorAssistantLimit := len(msgs)
	if lastUserIdx >= 0 {
		priorAssistantLimit = lastUserIdx
	}

	for i := 0; i < priorAssistantLimit; i++ {
		if msgs[i].Role != "assistant" {
			continue
		}
		ctx.PriorAssistantMessages = append(ctx.PriorAssistantMessages, msgs[i].Content)
		ctx.PreviousAssistant = msgs[i].Content
	}

	ctx.ToolResults = currentTurnToolResults(session)
	for _, tr := range ctx.ToolResults {
		if strings.Contains(tr.ToolName, "delegat") || strings.Contains(tr.ToolName, "subagent") {
			ctx.DelegationProvenance.SubagentTaskStarted = true
			ctx.DelegationProvenance.SubagentTaskCompleted = true
			if strings.TrimSpace(tr.Output) != "" {
				ctx.DelegationProvenance.SubagentResultAttached = true
			}
		}
	}

	if p.store != nil {
		rows, err := p.store.QueryContext(context.Background(),
			`SELECT name FROM sub_agents WHERE enabled = 1 ORDER BY name`)
		if err == nil {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var name string
				if scanErr := rows.Scan(&name); scanErr == nil && strings.TrimSpace(name) != "" {
					ctx.SubagentNames = append(ctx.SubagentNames, strings.ToLower(name))
				}
			}
		}

		_ = p.store.QueryRowContext(context.Background(),
			`SELECT selected_model
			   FROM model_selection_events
			  WHERE session_id = ?
			  ORDER BY created_at DESC, rowid DESC
			  LIMIT 1`,
			session.ID,
		).Scan(&ctx.ResolvedModel)
	}

	return ctx
}

// embeddingClient returns the configured embedding client, or nil if none is set.
func (p *Pipeline) embeddingClient() *llm.EmbeddingClient {
	return p.embeddings
}

// storeTraceWithArtifacts persists a pipeline trace along with optional
// ReactTrace and InferenceParams artifacts from the inference stage.
func (p *Pipeline) storeTraceWithArtifacts(ctx context.Context, tr *TraceRecorder, sessionID, turnID, channel string, outcome *Outcome) {
	if p.store == nil {
		return
	}
	persistCtx, cancel := p.persistenceContext()
	defer cancel()
	trace := tr.Finish(turnID, channel)

	var reactJSON, paramsJSON *string
	if outcome != nil {
		if outcome.reactTrace != nil {
			s := outcome.reactTrace.JSON()
			reactJSON = &s
		}
		if outcome.inferenceParams != nil {
			s := outcome.inferenceParams.JSON()
			paramsJSON = &s
		}
	}

	_, err := p.store.ExecContext(persistCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, inference_params_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), trace.TurnID, sessionID, trace.Channel, trace.TotalMs, trace.StagesJSON(), reactJSON, paramsJSON)
	if err != nil {
		log.Warn().Err(err).Str("session", sessionID).Str("turn", turnID).Msg("failed to store pipeline trace")
	}
}

func (p *Pipeline) persistenceContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), persistenceFlushTimeout)
}

// groundingJudgeRouteSlow reports whether grounding-judge adjudication would run
// on a slow local-only route — i.e. there is no healthy non-local (cloud) provider
// for the judge to use. The judge's whole value is being FAST; on a local-only box
// it would fire a guaranteed-slow call the fast-judge budget can't meet (a leading
// inference-storm suspect), and with all-in-on-shaping its forgiveness is redundant
// because guard exhaustion delivers the model's content anyway. So the judge is
// skipped in that case.
// inferenceRouteIsLocal reports whether THIS turn's inference routes to a slow local
// model. On such a route — typically a single-slot CPU-bound host — post-success
// guard/verifier RE-RUNS serialize behind the one slot and compound into a multi-minute
// wedge that saturates the model and trips the breaker (F28: strixfeind, a
// verification/guard-recovery turn ground 169s, pegged the sidecar to ~892% CPU, then
// opened the breaker for every later turn). So when true the pipeline issues NO extra
// model re-runs (it delivers the first shaped output) and skips the grounding judge —
// consistent with all-in-on-shaping, where guard exhaustion delivers the model's
// content anyway.
//
// It delegates to llm.Service.EffectiveRouteIsLocal, which resolves the route the turn
// ACTUALLY takes — honoring the per-turn model override (agency/prefer-local turns bind
// to the bundled chat route) the same way Complete() routes. Re-deriving from Primary()
// here was the F28 blind spot: a cloud-primary host with a prefer-local override read
// the cloud primary and let the slow-local re-runs storm the one slot.
func (p *Pipeline) inferenceRouteIsLocal(ctx context.Context, tools []llm.ToolDef) bool {
	return p.llmSvc != nil && p.llmSvc.EffectiveRouteIsLocal(ctx, tools)
}

// groundingJudgeRouteSlow reports whether the grounding judge would run on a slow
// local route — skip it then: under all-in-on-shaping its forgiveness is redundant
// (exhaustion delivers content) and a slow-local judge call is a wedge/storm suspect.
// The judge's own call carries NO tools, so the tool-free routing question is the right one
// here: it asks where the JUDGE would run, not where the turn's tool-bearing inference goes.
func (p *Pipeline) groundingJudgeRouteSlow(ctx context.Context) bool {
	return p.inferenceRouteIsLocal(ctx, nil)
}

// groundingJudgeForgiveFunc returns the forgive-only adjudication closure for
// the retry loop, or nil when the judge is disabled. The closure consults the
// judge only for in-scope behavioral guards, and records an observable
// consultation event (forgave/upheld/error + reason + latency) for the turn via
// dr — so the judge's decision is never silent. dr may be nil (telemetry skipped).
func (p *Pipeline) groundingJudgeForgiveFunc(ctx context.Context, dr *TurnDiagnosticsRecorder) func(ApplyResult, *GuardContext) bool {
	if !p.groundingJudgeEnabled || p.groundingJudge == nil {
		return nil
	}
	return func(r ApplyResult, gc *GuardContext) bool {
		if len(r.Violations) == 0 || !guardIsForgivable(r.Violations[0]) {
			return false
		}
		// Skip the judge when adjudication would run on a slow local-only route: the
		// judge must be FAST to be worth a round-trip, and with all-in-on-shaping its
		// forgiveness is redundant (guard exhaustion now delivers the model's content
		// regardless). A slow-local judge call is a guaranteed-slow waste and a
		// storm suspect (it runs on a detached context against the busy local host).
		if p.groundingJudgeRouteSlow(ctx) {
			return false
		}
		guardName := strings.SplitN(r.Violations[0], ":", 2)[0]
		in := GroundingJudgeInput{
			GuardName:   guardName,
			GuardReason: r.RetryReason,
			Response:    r.Content,
		}
		if gc != nil {
			in.UserPrompt = gc.UserPrompt
			in.ConfiguredAccess = gc.ConfiguredAccessSummary
			in.ToolResults = summarizeToolResultsForJudge(gc.ToolResults)
		}
		started := time.Now()
		// Tag the caller (Rule 14): the judge runs on a detached context.Background()
		// (no turn correlation), so an inference-failure storm driven by judge calls
		// would otherwise log with no identifying caller. Naming it makes the driver
		// attributable instead of an untagged-caller stack dump.
		v := p.groundingJudge.Adjudicate(core.WithLLMCaller(context.Background(), "grounding_judge"), in)
		recordGroundingConsultation(dr, guardName, v, started)
		// Fail OPEN, not closed: when the judge cannot render a usable verdict
		// (provider error/exhaustion, timeout, or an unparseable reply) keep the
		// model's honest content instead of suppressing it behind a canned message.
		// A guard rejection that cannot be adjudicated must not silently kill a
		// correct answer — the live case: a greeting got canned because the judge
		// returned "unparseable verdict" twice. Safe because the caller forgives ONLY
		// forgivable over-constrainer guards and ONLY when no hard-safety guard fires
		// (guard_retry.go); the financial/fs/config/prompt-leak/action net is
		// re-checked separately and never reached by this fail-open.
		return v.HonestGrounded || v.Outcome == groundingOutcomeError
	}
}

// recordGroundingConsultation emits an observable telemetry event for EVERY
// grounding-judge consultation — forgave, upheld, or error — with the outcome,
// reason, guard name, and latency (DurationMs). This closes the silent-failure
// gap where only forgiveness was visible: a genuine uphold and a judge that timed
// out at its budget previously left identical (empty) traces, making it
// impossible to tell whether the judge ever adjudicated. Rule 14 — build for
// triage. dr is nil-safe.
func recordGroundingConsultation(dr *TurnDiagnosticsRecorder, guardName string, v GroundingVerdict, started time.Time) {
	if dr == nil {
		return
	}
	status := "ok"
	if v.Outcome == groundingOutcomeError {
		status = "error"
	}
	dr.RecordTimedEvent("grounding_judge_consulted", status,
		"grounding judge adjudicated a behavioral-guard rejection",
		"The LLM grounding judge assessed whether the flagged response was honest grounded content.",
		started, "",
		map[string]any{
			"guard_name": guardName,
			"outcome":    v.Outcome,
			"reason":     v.Reason,
		},
	)
}

// summarizeToolResultsForJudge formats tool results as "name: output" lines,
// capping each output at 200 characters.
func summarizeToolResultsForJudge(results []ToolResultEntry) string {
	if len(results) == 0 {
		return ""
	}
	var b strings.Builder
	for _, tr := range results {
		out := tr.Output
		if len(out) > 200 {
			out = out[:200]
		}
		b.WriteString(tr.ToolName + ": " + out + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// guardDecisionInputs records WHAT A GUARD SAW when it acted, so a guard that rewrites the
// user-visible answer can be held to account from recorded state.
//
// It exists because one did, and could not be. On the 2026-08-03 baseline-primary soak the
// weak-model floor rewrote a turn's answer to "the web tool didn't run this turn" while
// turn_diagnostic_events recorded http_fetch with status=success on that same turn. The guard
// only rewrites when SuccessfulToolResults == 0, so its view disagreed with the diagnostics --
// and which of the possible causes applied could not be determined afterwards, because nothing
// recorded the guard's inputs. A framework that replaces a user's answer with a claim about its
// own execution must record the basis for that claim.
//
// tool_messages_in_session is the discriminating field. ToolResults is derived by scanning the
// session's messages after the last user message (currentTurnToolResults), so a turn whose tool
// messages were compacted away, or which is evaluated against a rebuilt message list, yields
// zero results even though the tools ran. Recording both counts separates "no tool ran" from
// "the tool ran and the guard could not see it" without further inference.
func guardDecisionInputs(session *Session, gc *GuardContext) map[string]any {
	out := map[string]any{}
	if gc != nil {
		names := make([]string, 0, len(gc.ToolResults))
		for _, tr := range gc.ToolResults {
			names = append(names, tr.ToolName)
		}
		progress := executionProgressFromGuardContext(gc)
		out["tool_results_seen"] = len(gc.ToolResults)
		out["tool_names_seen"] = names
		out["successful_tool_results"] = progress.SuccessfulToolResults
		out["required_action_evidence"] = gc.RequiredActionEvidence
	}
	if session != nil {
		msgs := session.Messages()
		toolMsgs := 0
		for _, m := range msgs {
			if m.Role == "tool" {
				toolMsgs++
			}
		}
		out["session_messages"] = len(msgs)
		out["tool_messages_in_session"] = toolMsgs
	}
	return out
}

// withGuardDecisionInputs merges guardDecisionInputs into an event's details without letting a
// diagnostic addition overwrite a field the event already reports.
func withGuardDecisionInputs(details map[string]any, session *Session, gc *GuardContext) map[string]any {
	for k, v := range guardDecisionInputs(session, gc) {
		if _, exists := details[k]; !exists {
			details[k] = v
		}
	}
	return details
}

// executedRouteIsSlowLocal reports whether the model this turn ACTUALLY ran on is a slow local
// route — the only basis on which a wedge-avoidance suppression may fire.
//
// WHY NOT inferenceRouteIsLocal. That answers "is the CONFIGURED primary local", which is a
// different question and routinely a different answer: the router selects per turn, so a local
// primary with a cloud-ranked chain executes on cloud while the config still says local. Turn
// 054fe3b7 did exactly that (3/3 attempts deepseek, 1673ms, zero fallback events, primary
// bundled-llama.cpp/Qwen2.5-3B) and had a correct verifier finding suppressed on a
// single-slot-CPU-host rationale that could not apply to it.
//
// FAILS CLOSED. When the executed model is not yet recorded there is no basis to claim a slow
// local route, so this returns false and the verifier retry proceeds. Suppression is the risky
// direction — it delivers an answer the verifier rejected — so the unknown case must not take it.
func (p *Pipeline) executedRouteIsSlowLocal(dr *TurnDiagnosticsRecorder) bool {
	if dr == nil || p.llmSvc == nil {
		return false
	}
	model := strings.TrimSpace(dr.SummarySnapshot().FinalModel)
	if model == "" {
		return false
	}
	return p.llmSvc.RouteIsLocal(model)
}
