// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/db"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
)

func (l *Loop) enforceToolPolicy(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.policy == nil {
		// Fail CLOSED: with no policy engine wired we cannot evaluate authority, so a
		// dangerous/forbidden tool must NOT proceed ungated. Prod always builds the
		// engine (daemon_phases.go); this guards a misconfiguration or test harness from
		// silently disabling the security gate for EVERY tool, scoped_cli and bash alike.
		if l.tools != nil {
			if t := l.tools.Get(execToolName); t != nil && t.Risk() >= agenttools.RiskDangerous {
				result := "Tool denied: no policy engine is configured, so a dangerous tool cannot be authorized."
				l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, result, ledgervocab.ToolCallStatusDenied, true, 0)
				// Audited like any other denial. This one is arguably the MORE important of the
				// two to record: it fires only when the policy engine is missing, which is a
				// misconfiguration, and the audit row is the evidence that the fail-closed gate
				// held rather than the tool having quietly run.
				decision := policy.DecisionResult{
					Rule:   policy.RuleFailClosedNoPolicyEngine,
					Reason: "no policy engine is configured, so a dangerous tool cannot be authorized",
				}
				l.recordPolicyDecision(ctx, session, execToolName, decision)
				l.stopToolPathIfFinal(ctx, execToolName, decision)
				log.Error().Str("tool", execToolName).Str("session", session.ID).
					Msg("policy engine missing; denying dangerous tool (fail-closed)")
				return true
			}
		}
		return false
	}
	decision := l.policy.EvaluateWithTools(&policy.ToolCallRequest{
		ToolName:      execToolName,
		Arguments:     execArgs,
		Authority:     session.Authority,
		SecurityClaim: session.SecurityClaim,
	}, l.tools)
	if !decision.Denied() {
		return false
	}
	l.resetReadOnlyExploration()
	result := policy.FormatDeniedToolResult(execToolName, session.Channel, decision, session.Authority, session.SecurityClaim)
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, result, ledgervocab.ToolCallStatusDenied, true, 0)
	l.recordPolicyDecision(ctx, session, execToolName, decision)
	l.stopToolPathIfFinal(ctx, execToolName, decision)
	log.Warn().Str("tool", execToolName).Str("reason", decision.Reason).Str("session", session.ID).Msg("tool call denied by policy")
	return true
}

// stopToolPathIfFinal records a denial that no retry can pass (KOP-394) so act ends the turn after
// this batch and the reply states it. The trail event names the rule and that the loop stopped.
func (l *Loop) stopToolPathIfFinal(ctx context.Context, toolName string, decision policy.DecisionResult) {
	if !decision.EndsToolPath() {
		return
	}
	l.rememberPolicyStop(toolName, decision)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent(policyStopEvent, "warn",
			"policy denial ended the tool path; the model is not asked again",
			"The denial judged the sender or the tool, not the arguments, so no retry in this turn can pass it.",
			map[string]any{"tool": toolName, "rule": decision.Rule, "reason": decision.Reason, "loop_stopped": true})
	}
}

// policyStopEvent is the turn-trail event for a denial that ended the tool path.
const policyStopEvent = "policy_denial_ended_tool_path"

func (l *Loop) resolveExecutableToolName(ctx context.Context, session *Session, tc llm.ToolCall) string {
	execToolName := tc.Function.Name
	if canonicalName, changed := agenttools.CanonicalToolNameForSelectedSurface(tc.Function.Name, selectedToolNamesForTurnSurface(session)); changed {
		execToolName = canonicalName
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_name_alias_normalized", "info",
				"tool-call name alias normalized before execution",
				"The framework mapped a model-facing tool alias to the selected canonical tool before selected-surface enforcement.",
				map[string]any{
					"tool_call_id": tc.ID,
					"requested":    tc.Function.Name,
					"canonical":    execToolName,
				},
			)
		}
	}
	// Redirect a hallucinated integration NAME / guessed verb to the real registered
	// tool even when it is not yet on the surface (the catalog auto-hydrate then
	// surfaces it) — e.g. a "proton_bridge" call becomes read_inbox instead of
	// dead-ending on a not-on-surface block the model narrates as a capability denial.
	if l.tools != nil {
		if canonicalName, changed := agenttools.KnownRegisteredAlias(execToolName, func(n string) bool { return l.tools.Get(n) != nil }); changed {
			requested := execToolName
			execToolName = canonicalName
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_name_alias_normalized", "info",
					"hallucinated tool name mapped to the real registered tool",
					"The framework redirected a model-facing integration name / guessed verb to the real registered tool so the catalog auto-hydrate can surface it, instead of dead-ending on a not-on-surface block.",
					map[string]any{"tool_call_id": tc.ID, "requested": requested, "canonical": canonicalName},
				)
			}
		}
	}
	if canonicalName, changed := agenttools.CanonicalSourceReadToolForExpectedURL(execToolName, selectedToolNamesForTurnSurface(session), session.ExpectedSourceURLs()); changed {
		previousToolName := execToolName
		execToolName = canonicalName
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_source_read_tool_normalized", "info",
				"direct URL source-read routed to canonical fetch tool",
				"The framework mapped a source-read search call to the selected URL-fetching tool because the operator supplied an explicit source URL.",
				map[string]any{
					"tool_call_id": tc.ID,
					"requested":    previousToolName,
					"canonical":    execToolName,
				},
			)
		}
	}
	return execToolName
}

// buildRequestToolsHook returns the request_tools hydration closure for a turn.
// It resolves names against the full registry, appends matching defs to the
// session's selected set (dedup, no drop), and reports unknown names. The next
// BuildRequest reflects the grown set (ContextBuilder refreshes from the session).
func buildRequestToolsHook(ctx context.Context, session *Session, reg *ToolRegistry, ec *llm.EmbeddingClient) func([]string) ([]string, []string) {
	return func(names []string) (loaded, unknown []string) {
		current := slices.Clone(session.SelectedToolDefs())
		have := make(map[string]struct{}, len(current))
		for _, d := range current {
			have[d.Function.Name] = struct{}{}
		}
		var semanticResolved map[string]string
		for _, name := range names {
			name = strings.TrimSpace(name)
			// Resolve bare names (e.g. browser_navigate) to the unique registered
			// namespaced MCP tool (mcp__playwright__browser_navigate). Returns ""
			// when unknown or ambiguous, so we never hydrate the wrong tool.
			canonical := reg.ResolveName(name)
			if canonical == "" {
				// KOP-199: resolve capability descriptions semantically via the
				// embedder so the model gets the right tool in one step.
				if resolved, _, ok := agenttools.ResolveSemanticToolName(ctx, reg, ec, name); ok {
					canonical = resolved
					if semanticResolved == nil {
						semanticResolved = map[string]string{}
					}
					semanticResolved[name] = resolved
				}
			}
			if canonical == "" {
				unknown = append(unknown, name)
				continue
			}
			// On a read-only-confined turn (agency observe/summarize/diagnose), do
			// not hydrate a state-changing tool onto the surface — mirror
			// filterReadOnlyToolDefs so request_tools cannot re-admit what the
			// read-only filter removed. Execution is also blocked downstream, but the
			// surface must not advertise a write tool the turn may not use. This
			// matters because the mandatory floor now guarantees request_tools on
			// every read-only turn.
			if mutatingToolBlockedUnderReadOnlySurface(session, canonical) {
				unknown = append(unknown, name)
				continue
			}
			// A tool already listed moves to the tail too. The tool budget keeps the tail, and a
			// listed tool it evicted stayed evicted while the model was told it was loaded (turn
			// f5d2fe9a, 2026-12-05: ghola, then a raw <tool_call> as the reply).
			if _, dup := have[canonical]; dup {
				current = slices.DeleteFunc(current, func(d llm.ToolDef) bool { return d.Function.Name == canonical })
			}
			current = append(current, reg.DefFor(canonical))
			have[canonical] = struct{}{}
			loaded = append(loaded, canonical)
			// KOP-400: load the tools a task needs together with this one, so the
			// model does not spend a request_tools round trip (and, on a local model,
			// a full prompt re-read) per companion. Same read-only check as above.
			for _, companion := range agenttools.ToolCompanions(canonical) {
				if _, dup := have[companion]; dup || reg.ResolveName(companion) != companion {
					continue
				}
				if mutatingToolBlockedUnderReadOnlySurface(session, companion) {
					continue
				}
				current = append(current, reg.DefFor(companion))
				have[companion] = struct{}{}
				loaded = append(loaded, companion)
			}
		}
		hydrateTurnSurface(ctx, session, "request_tools", current)
		// Rule 14: record the hydration attempt (requested / loaded / unknown) so a
		// later capability-denial is traceable to a request_tools call from recorded
		// state instead of being a guess — the discover->hydrate chain was previously
		// invisible to turn_diagnostics.
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			details := map[string]any{"requested": names, "loaded": loaded, "unknown": unknown}
			if len(semanticResolved) > 0 {
				details["semantic_resolved"] = semanticResolved
			}
			obs.RecordEvent("tools_hydrated", "ok",
				"request_tools hydrated tools onto the surface",
				"The model widened its tool surface via request_tools.",
				details)
		}
		return loaded, unknown
	}
}

// buildListToolsHook returns the get_tool_list discovery hook. The embedder ranks
// the registry against the query by meaning; when it abstains, the hook returns the
// full catalog. Closes over the registry so a tool compacted out of the passive
// injected catalog is still discoverable on demand.
func buildListToolsHook(ctx context.Context, reg *ToolRegistry, ec *llm.EmbeddingClient) func(string) ([]agenttools.ToolCatalogEntry, bool) {
	return func(query string) ([]agenttools.ToolCatalogEntry, bool) {
		return agenttools.RankCatalog(ctx, reg, ec, query, agenttools.ToolCatalogRankLimit)
	}
}

// buildSearchCapabilitiesHook returns the search_capabilities hook. It ranks the
// registry and the skills by meaning, and marks each tool match against this
// turn's surface: on it, loadable with request_tools, or not loadable this turn
// (a frozen surface without request_tools, or a write tool on a read-only turn).
func buildSearchCapabilitiesHook(session *Session, reg *ToolRegistry, ec *llm.EmbeddingClient) func(context.Context, string, []agenttools.CapabilitySkill) (agenttools.CapabilitySearchResult, error) {
	searcher := agenttools.CapabilitySearcher{
		Registry:  reg,
		Embedder:  ec,
		OnSurface: func(name string) bool { return toolAllowedForTurnSurface(session, name) },
		Loadable: func(name string) bool {
			return surfaceWidenAllowed(session) && !mutatingToolBlockedUnderReadOnlySurface(session, name)
		},
	}
	return searcher.Search
}

func (l *Loop) fileBackupLedger(session *Session) *agenttools.TurnFileBackupLedger {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.turnFileBackups == nil {
		sid := "session"
		reqID := ""
		if session != nil {
			if strings.TrimSpace(session.ID) != "" {
				sid = session.ID
			}
			reqID = strings.TrimSpace(session.ActiveTurnID())
		}
		if reqID == "" {
			reqID = agenttools.NewRequestBackupID()
		}
		l.turnFileBackups = agenttools.NewTurnFileBackupLedgerForRequest(l.config.TurnBackupRoot, sid, reqID)
	}
	return l.turnFileBackups
}

func (l *Loop) buildToolContext(session *Session) *ToolContext {
	agentID := strings.TrimSpace(session.AgentID)
	if agentID == "" {
		agentID = l.config.DefaultAgentID
	}
	return &ToolContext{
		SessionID:                session.ID,
		AgentID:                  agentID,
		AgentName:                session.AgentName,
		Workspace:                session.Workspace,
		PathAnchor:               singleInspectionRoot(session),
		DestinationRoot:          session.DestinationTargetRoot(),
		ExpectedArtifactPaths:    session.ExpectedArtifactPaths(),
		ExpectedSourceURLs:       session.ExpectedSourceURLs(),
		AllowedPaths:             session.AllowedPaths,
		ProtectedReadOnlyPaths:   session.SourceArtifacts(),
		FileBackups:              l.fileBackupLedger(session),
		Channel:                  session.Channel,
		RecipientID:              session.ReplyRecipient,
		Store:                    db.QuerierOrNil(l.store),
		Browser:                  l.browser,
		Identity:                 l.identity,
		ReceiptRetentionMaxCount: l.config.ReceiptRetentionMaxCount,
		ListDirectoryMaxEntries:  l.config.ListDirectoryMaxEntries,
		ReadFileMaxBytes:         l.config.ReadFileMaxBytes,
		RecalledToolCallIDs:      &l.recallDedup,
		BrowserActuation:         l.config.BrowserActuation,
		BashUnconfined:           l.config.BashUnconfined,
		BashExtraWritableRoots:   l.config.BashExtraWritableRoots,
		BashEnvPassthrough:       l.config.BashEnvPassthrough,
		ProtectedPaths:           l.config.ProtectedPaths,
		Authority:                session.Authority,
		SubagentRunner:           l.subagentRunner,
		DelegationDepth:          l.delegationDepth,
		MemoryBudgets:            l.config.MemoryBudgets,
	}
}

func (l *Loop) normalizeToolExecutionArgs(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string, tctx *ToolContext, normFactory *agenttools.NormalizationFactory) (string, bool) {
	callNorm := normFactory.NormalizeToolCall(agenttools.ToolCallNormalizationInput{
		ToolName:      execToolName,
		RawArguments:  tc.Function.Arguments,
		RequestModel:  "",
		ResponseModel: "",
		Provider:      "",
	})
	switch callNorm.Disposition {
	case agenttools.NormalizationQualifiedTransform:
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_normalized", "warning",
				"tool-call arguments normalized before execution",
				"The framework repaired malformed tool-call arguments before executing the tool.",
				map[string]any{
					"tool_call_id":  tc.ID,
					"tool_name":     execToolName,
					"transformer":   callNorm.Transformer,
					"fidelity":      string(callNorm.Fidelity),
					"disposition":   string(callNorm.Disposition),
					"original_args": agenttools.RedactToolInput(tc.Function.Arguments),
				},
			)
		}
	case agenttools.NormalizationTransformFailed, agenttools.NormalizationNoQualifiedTransformer:
		l.resetReadOnlyExploration()
		output := "[Tool " + execToolName + " rejected]: malformed structured arguments could not be normalized before execution"
		if callNorm.Reason != "" {
			output += " (" + callNorm.Reason + ")"
		}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_normalization_failed", "error",
				"tool-call arguments were rejected before execution",
				"The framework blocked a malformed tool call because it could not normalize the structured arguments safely.",
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"transformer":  callNorm.Transformer,
					"fidelity":     string(callNorm.Fidelity),
					"disposition":  string(callNorm.Disposition),
					"reason":       callNorm.Reason,
					"raw_args":     agenttools.RedactToolInput(tc.Function.Arguments),
				},
			)
		}
		l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, ledgervocab.ToolCallStatusInvalidArguments, true, 0)
		return "", false
	}

	execArgs := callNorm.Arguments
	if execArgs == "" {
		execArgs = tc.Function.Arguments
	}
	normalizers := []struct {
		event           string
		status          string
		operatorSummary string
		userSummary     string
		normalize       func(string, string) (string, bool)
	}{
		{
			event:           "tool_call_source_read_args_normalized",
			status:          "info",
			operatorSummary: "source-read tool arguments completed from operator URL",
			userSummary:     "The framework filled a missing source-read target from the current turn's explicit operator-provided URL before policy evaluation and tool execution.",
			normalize:       tctx.NormalizeSourceReadArguments,
		},
		{
			event:           "tool_call_artifact_write_args_normalized",
			status:          "warning",
			operatorSummary: "artifact-write tool arguments normalized before execution",
			userSummary:     "The framework repaired a malformed artifact-write argument shape using the current turn's operator-specified destination before policy evaluation and tool execution.",
			normalize:       tctx.NormalizeArtifactWriteArguments,
		},
		{
			event:           "tool_call_path_alias_normalized",
			status:          "info",
			operatorSummary: "filesystem path alias normalized before policy",
			userSummary:     "The framework canonicalized an operator-facing filesystem path alias to an allowed absolute path before policy evaluation and tool execution.",
			normalize:       tctx.NormalizeAllowedFilesystemPathAliases,
		},
		{
			event:           "tool_call_memory_recall_args_normalized",
			status:          "info",
			operatorSummary: "memory-recall query completed from current turn",
			userSummary:     "The framework filled a missing memory-recall query from the current user request before policy evaluation and tool execution.",
			normalize: func(toolName, args string) (string, bool) {
				return normalizeMemoryRecallArgsFromSession(toolName, args, session)
			},
		},
		{
			event:           "tool_call_cron_alias_normalized",
			status:          "info",
			operatorSummary: "cron create arguments normalized from session context",
			userSummary:     "The framework filled missing cron create fields from an explicit recent user-defined alias before policy evaluation and tool execution.",
			normalize: func(toolName, args string) (string, bool) {
				return normalizeCronCreateArgsFromSession(toolName, args, session)
			},
		},
	}
	for _, stage := range normalizers {
		normalizedArgs, changed := stage.normalize(execToolName, execArgs)
		if !changed {
			continue
		}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent(stage.event, stage.status, stage.operatorSummary, stage.userSummary, map[string]any{
				"tool_call_id":  tc.ID,
				"tool_name":     execToolName,
				"original_args": execArgs,
				"normalized":    normalizedArgs,
			})
		}
		execArgs = normalizedArgs
	}
	return execArgs, true
}
