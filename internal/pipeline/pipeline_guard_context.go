// Code organization: part of package pipeline, split from pipeline.go (~500-line cap).
package pipeline

import (
	"context"
	"strings"

	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/retrypolicy"
	"kopos/internal/pipeline/trace"
	"kopos/internal/pipeline/turndiag"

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
func recordGuardContentRewrite(dr *turndiag.TurnDiagnosticsRecorder, before string, res guards.ApplyResult) {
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
func (p *Pipeline) buildGuardContext(session *Session) *guards.GuardContext {
	if session == nil {
		return nil
	}

	ctx := &guards.GuardContext{
		AgentName:              session.AgentName,
		DestinationRoot:        session.DestinationTargetRoot(),
		InspectionRoots:        session.InspectionTargetRoots(),
		MemoryContext:          session.MemoryContext(),
		MemoryIndex:            session.MemoryIndex(),
		RequiredActionEvidence: session.RequiredActionEvidence(),
		TurnLeansInspection:    session.TurnLeansInspection(),
		TurnLeansLiveWeb:       session.TurnLeansLiveWeb(),
	}
	ctx.UseClassifiers(p.classifiers)

	populateGuardToolNames(ctx, session)
	if intent := strings.TrimSpace(session.TaskIntent()); intent != "" {
		ctx.Intents = append(ctx.Intents, intent)
	}
	if action := strings.TrimSpace(session.TaskPlannedAction()); action == "delegate_to_specialist" || action == "compose_subagent" {
		ctx.Intents = append(ctx.Intents, "delegation")
	}
	populateGuardMessages(ctx, session)
	populateGuardDelegationProvenance(ctx, session)
	p.populateGuardStoreMetadata(ctx, session.ID)

	return ctx
}

func populateGuardToolNames(ctx *guards.GuardContext, session *Session) {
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
}

func populateGuardMessages(ctx *guards.GuardContext, session *Session) {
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
}

func populateGuardDelegationProvenance(ctx *guards.GuardContext, session *Session) {
	ctx.ToolResults = currentTurnToolResults(session)
	for _, tr := range ctx.ToolResults {
		if !strings.Contains(tr.ToolName, "delegat") && !strings.Contains(tr.ToolName, "subagent") {
			continue
		}
		ctx.DelegationProvenance.SubagentTaskStarted = true
		ctx.DelegationProvenance.SubagentTaskCompleted = true
		if strings.TrimSpace(tr.Output) != "" {
			ctx.DelegationProvenance.SubagentResultAttached = true
		}
	}
}

func (p *Pipeline) populateGuardStoreMetadata(ctx *guards.GuardContext, sessionID string) {
	if p.store == nil {
		return
	}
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
		sessionID,
	).Scan(&ctx.ResolvedModel)
}

// embeddingClient returns the configured embedding client, or nil if none is set.
func (p *Pipeline) embeddingClient() *llm.EmbeddingClient {
	return p.classifiers.Embeddings
}

// storeTraceWithArtifacts persists a pipeline trace along with optional
// ReactTrace and InferenceParams artifacts from the inference stage.
func (p *Pipeline) storeTraceWithArtifacts(ctx context.Context, tr *trace.TraceRecorder, sessionID, turnID, channel string, outcome *Outcome) {
	if p.store == nil {
		return
	}
	persistCtx, cancel := p.persistenceContext()
	defer cancel()
	pt := tr.Finish(turnID, channel)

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
		db.NewID(), pt.TurnID, sessionID, pt.Channel, pt.TotalMs, pt.StagesJSON(), reactJSON, paramsJSON)
	if err != nil {
		log.Warn().Err(err).Str("session", sessionID).Str("turn", turnID).Msg("failed to store pipeline trace")
	}
}

func (p *Pipeline) persistenceContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), persistenceFlushTimeout)
}

// inferenceRouteIsLocal reports whether THIS turn's inference routes to a slow local
// model. On such a route — typically a single-slot CPU-bound host — post-success
// guard RE-RUNS serialize behind the one slot and compound into a multi-minute
// wedge that saturates the model and trips the breaker (F28: strixfeind, a
// verification/guard-recovery turn ground 169s, pegged the sidecar to ~892% CPU, then
// opened the breaker for every later turn). So when true the pipeline issues NO extra
// model re-runs (it delivers the first shaped output) —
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
func guardDecisionInputs(session *Session, gc *guards.GuardContext) map[string]any {
	out := map[string]any{}
	if gc != nil {
		names := make([]string, 0, len(gc.ToolResults))
		for _, tr := range gc.ToolResults {
			names = append(names, tr.ToolName)
		}
		progress := retrypolicy.ExecutionProgressFromGuardContext(gc)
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
func withGuardDecisionInputs(details map[string]any, session *Session, gc *guards.GuardContext) map[string]any {
	for k, v := range guardDecisionInputs(session, gc) {
		if _, exists := details[k]; !exists {
			details[k] = v
		}
	}
	return details
}
