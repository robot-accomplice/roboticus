// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/policy"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
)

// enforceApprovalGate applies the operator's approval policy to one tool call. It
// returns true when the call must NOT execute.
//
// The gate is FAIL CLOSED when approvals.enabled is true: a gated tool waits for an
// operator decision, and an unknown, denied, cancelled or expired decision never runs
// the tool. See awaitApprovalDecision (synchronous) and yieldForApproval (async).
func (l *Loop) enforceApprovalGate(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.approvals == nil {
		return false
	}
	// Blocked tools are rejected outright. A gated tool waits for an operator decision
	// when approvals.enabled is true. It logs a warning and proceeds only when approval
	// enforcement is off, which the branch below states again at the point it happens.
	//
	// ClassifyCall, not ClassifyTool: an [[approvals.rules]] entry decides on the CALL's arguments,
	// so the same tool can pass for an internal recipient and ask for an external one. matchedRule
	// names the rule that decided, and rides into the diagnostics so an operator reading the event
	// trail can tell which of several rules acted.
	classification, matchedRule := l.approvals.ClassifyCall(execToolName, execArgs)
	switch classification {
	case policy.ToolBlocked:
		l.resetReadOnlyExploration()
		output := policy.FormatBlockedToolResult(execToolName)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_blocked_by_approval", "error",
				"tool call blocked by approval policy",
				"The framework rejected a tool call because the operator listed the tool under approvals.blocked_tools.",
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"reason_code":  "tool_blocked",
					"matched_rule": matchedRule,
				},
			)
		}
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, db.ToolCallStatusBlocked, true, 0)
		log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("tool call blocked by approval classification")
		return true
	case policy.ToolGated:
		if !l.approvals.Enabled() {
			// Approval enforcement is off: keep the audited warn-and-proceed behavior so a
			// gated_tools list without approvals.enabled never silently changes execution
			// semantics.
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_gated", "warning",
					"gated tool executed without explicit approval",
					"The framework executed a tool configured as gated. Approval enforcement is off (approvals.enabled=false), so gated tools proceed with a warning for the audit log.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"reason_code":  "tool_gated",
						"matched_rule": matchedRule,
					},
				)
			}
			log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("gated tool executed (approval enforcement off)")
			return false
		}
		// Enforce. Two models: synchronous block (the turn goroutine waits), or async
		// yield-resume (the turn suspends and a reconciler resumes it after approval).
		if l.approvals.Async() {
			return l.yieldForApproval(ctx, session, tc, execToolName, execArgs)
		}
		return l.awaitApprovalDecision(ctx, session, tc, execToolName, execArgs)
	}
	return false
}

// yieldForApproval is the async (yield-resume) gate for a gated tool call. On each entry it
// reads the persisted decision: approved -> proceed to execution (idempotent, because a call
// with a committed tool-result message is no longer pending); denied/timed_out -> record a
// model-visible result and skip; pending/unknown -> open the request on first sight and
// SUSPEND the turn (set l.suspended), returning skip so act/Run unwind and Run returns
// ErrTurnSuspended. The turn goroutine is freed; a reconciler re-runs the turn after approval.
func (l *Loop) yieldForApproval(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	approvalID := resolveAsyncApprovalID(ctx, tc, session.ID, execToolName, execArgs)
	switch l.approvals.Status(approvalID) {
	case policy.ApprovalApproved:
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_approved", "ok",
				"gated tool call approved (resumed)",
				"The operator approved the gated tool call; the suspended turn resumed and will now run it.",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName})
		}
		return false // proceed to execution
	case policy.ApprovalDenied, policy.ApprovalTimedOut:
		l.resetReadOnlyExploration()
		output := fmt.Sprintf("Tool %s was not approved by the operator; it did not run. "+
			"Ask the operator to approve it, or choose a different action.", execToolName)
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, string(l.approvals.Status(approvalID)), true, 0)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_denied_by_approval", "error",
				"gated tool call not approved",
				"The gated tool call was denied or timed out awaiting approval, so it did not run.",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName})
		}
		return true // skip; the loop continues so the model sees the denial
	default: // pending (already open, re-entered) or unknown (first sight)
		if l.approvals.Status(approvalID) == policy.ApprovalStatus("") {
			l.approvals.RequestApproval(approvalID, execToolName, execArgs, session.ID, core.TurnIDFromCtx(ctx), approvalRequester(session))
		}
		l.suspended = &suspendInfo{approvalID: approvalID, toolName: execToolName, toolCallID: tc.ID}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_suspended_for_approval", "warning",
				"turn suspended awaiting operator approval",
				"A gated tool call yielded the turn; it will resume after the operator approves via /api/approvals.",
				map[string]any{"approval_id": approvalID, "tool_call_id": tc.ID, "tool_name": execToolName})
		}
		return true // skip; act/Run unwind and Run returns ErrTurnSuspended
	}
}

// awaitApprovalDecision creates a pending approval for a gated tool call and blocks
// the turn until an operator approves or denies it (or it times out). Approved →
// proceed to execution; denied/timed-out → record a non-error-free tool result the
// model sees next turn and skip execution. The wait resolves on the SAME shared
// ApprovalManager the daemon's /api/approvals routes mutate, so an operator decision
// resumes the turn immediately. It is fail-closed: an unknown, cancelled, or expired
// request never executes the tool.
func (l *Loop) awaitApprovalDecision(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	turnID := core.TurnIDFromCtx(ctx)
	approvalID := fmt.Sprintf("%s:%s:%s", turnID, execToolName, tc.ID)
	l.approvals.RequestApproval(approvalID, execToolName, execArgs, session.ID, turnID, approvalRequester(session))
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_awaiting_approval", "warning",
			"gated tool call awaiting operator approval",
			"The framework paused a gated tool call and is waiting for the operator to approve or deny it.",
			map[string]any{"approval_id": approvalID, "tool_call_id": tc.ID, "tool_name": execToolName},
		)
	}

	// The wait below blocks on a HUMAN. Both events that conclude it are TIMED from this
	// instant for the same reason tool_call_finished is: a milestone's duration is the gap
	// since the previous event ended, so an operator who took four minutes to decide would be
	// recorded as four minutes of framework latency -- enough on its own to fail the release
	// soak's framework-latency gate, and to point an RCA at the framework for time a person
	// spent thinking. Stamping the wait onto the event that ends it keeps duration_ms meaning
	// the cost of the work the event reports, and starts the next milestone's gap after it.
	waitStarted := time.Now()
	status := l.approvals.Wait(ctx, approvalID)
	if status == policy.ApprovalApproved {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordTimedEvent("tool_call_approved", "ok",
				"gated tool call approved",
				"The operator approved the gated tool call; it will now run.",
				waitStarted, "",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName},
			)
		}
		return false // proceed to execution
	}

	// Denied or timed out: do not execute.
	l.resetReadOnlyExploration()
	output := fmt.Sprintf("Tool %s was not approved by the operator (%s); it did not run. "+
		"Ask the operator to approve it, or choose a different action.", execToolName, status)
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, string(status), true, 0)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordTimedEvent("tool_call_denied_by_approval", "error",
			"gated tool call not approved",
			"The gated tool call was denied or timed out awaiting approval, so it did not run.",
			waitStarted, "",
			map[string]any{"approval_id": approvalID, "tool_name": execToolName, "decision": string(status)},
		)
	}
	return true // do not execute
}

func (l *Loop) enforceToolPolicy(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.policy == nil {
		// Fail CLOSED: with no policy engine wired we cannot evaluate authority, so a
		// dangerous/forbidden tool must NOT proceed ungated. Prod always builds the
		// engine (daemon_phases.go); this guards a misconfiguration or test harness from
		// silently disabling the security gate for EVERY tool, scoped_cli and bash alike.
		if l.tools != nil {
			if t := l.tools.Get(execToolName); t != nil && t.Risk() >= agenttools.RiskDangerous {
				result := "Tool denied: no policy engine is configured, so a dangerous tool cannot be authorized."
				l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, result, db.ToolCallStatusDenied, true, 0)
				// Audited like any other denial. This one is arguably the MORE important of the
				// two to record: it fires only when the policy engine is missing, which is a
				// misconfiguration, and the audit row is the evidence that the fail-closed gate
				// held rather than the tool having quietly run.
				l.recordPolicyDecision(ctx, execToolName, policy.DecisionResult{
					Rule:   "fail_closed_no_policy_engine",
					Reason: "no policy engine is configured, so a dangerous tool cannot be authorized",
				})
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
	result := policy.FormatDeniedToolResult(execToolName, decision, session.Authority, session.SecurityClaim)
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, result, db.ToolCallStatusDenied, true, 0)
	l.recordPolicyDecision(ctx, execToolName, decision)
	log.Warn().Str("tool", execToolName).Str("reason", decision.Reason).Str("session", session.ID).Msg("tool call denied by policy")
	return true
}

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
func buildRequestToolsHook(ctx context.Context, session *Session, reg *ToolRegistry, _ *llm.EmbeddingClient) func([]string) ([]string, []string) {
	return func(names []string) (loaded, unknown []string) {
		current := session.SelectedToolDefs()
		have := make(map[string]struct{}, len(current))
		for _, d := range current {
			have[d.Function.Name] = struct{}{}
		}
		for _, name := range names {
			name = strings.TrimSpace(name)
			// Resolve bare names (e.g. browser_navigate) to the unique registered
			// namespaced MCP tool (mcp__playwright__browser_navigate). Returns ""
			// when unknown or ambiguous, so we never hydrate the wrong tool.
			canonical := reg.ResolveName(name)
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
			if session != nil && session.ReadOnlyToolSurface() && !agenttools.IsReadOnlyExploration(canonical) {
				unknown = append(unknown, name)
				continue
			}
			if _, dup := have[canonical]; !dup {
				current = append(current, reg.DefFor(canonical))
				have[canonical] = struct{}{}
			}
			loaded = append(loaded, canonical)
		}
		session.SetSelectedToolDefs(current)
		// Rule 14: record the hydration attempt (requested / loaded / unknown) so a
		// later capability-denial is traceable to a request_tools call from recorded
		// state instead of being a guess — the discover->hydrate chain was previously
		// invisible to turn_diagnostics.
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tools_hydrated", "ok",
				"request_tools hydrated tools onto the surface",
				"The model widened its tool surface via request_tools.",
				map[string]any{"requested": names, "loaded": loaded, "unknown": unknown})
		}
		return loaded, unknown
	}
}

// buildListToolsHook returns the get_tool_list discovery hook: the full registry as
// name+description catalog entries, optionally filtered by a case-insensitive query on
// name or description. Closes over the registry so a tool compacted out of the passive
// injected catalog is still discoverable on demand.
func buildListToolsHook(reg *ToolRegistry) func(string) []agenttools.ToolCatalogEntry {
	return func(query string) []agenttools.ToolCatalogEntry {
		q := strings.ToLower(strings.TrimSpace(query))
		var out []agenttools.ToolCatalogEntry
		for _, nd := range reg.NamesWithDescriptions() {
			name, desc := nd[0], nd[1]
			if q != "" && !strings.Contains(strings.ToLower(name), q) && !strings.Contains(strings.ToLower(desc), q) {
				continue
			}
			out = append(out, agenttools.ToolCatalogEntry{Name: name, Description: desc})
		}
		return out
	}
}

func (l *Loop) buildToolContext(session *Session) *ToolContext {
	return &ToolContext{
		ContextWindowTokens:      l.modelContextWindow(),
		SessionID:                session.ID,
		AgentID:                  session.AgentID,
		AgentName:                session.AgentName,
		Workspace:                session.Workspace,
		PathAnchor:               singleInspectionRoot(session),
		DestinationRoot:          session.DestinationTargetRoot(),
		ExpectedArtifactPaths:    session.ExpectedArtifactPaths(),
		ExpectedSourceURLs:       session.ExpectedSourceURLs(),
		AllowedPaths:             session.AllowedPaths,
		ProtectedReadOnlyPaths:   session.SourceArtifacts(),
		Channel:                  session.Channel,
		RecipientID:              session.ReplyRecipient,
		Store:                    db.QuerierOrNil(l.store),
		Browser:                  l.browser,
		Identity:                 l.identity,
		ReceiptRetentionMaxCount: l.config.ReceiptRetentionMaxCount,
		BrowserActuation:         l.config.BrowserActuation,
		BashUnconfined:           l.config.BashUnconfined,
		BashExtraWritableRoots:   l.config.BashExtraWritableRoots,
		Authority:                session.Authority,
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
		l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, db.ToolCallStatusInvalidArguments, true, 0)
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

// approvalRequester reads WHO asked for this turn from the claim the pipeline resolved onto the
// session (stage 8). It is recorded with the approval so the reconciler can rebuild THIS turn's
// authority on resume -- a resume continues the original turn, and without the requester it resolves
// to anonymous/External, gets the approved tool refused, and strands the row under at-most-once.
//
// A zero Requester means unknown (no claim resolved, e.g. a non-channel turn) and is recorded as
// empty. The reconciler must treat empty as unknown rather than build a claim for sender "".
func approvalRequester(session *Session) policy.Requester {
	if session == nil || session.SecurityClaim == nil {
		return policy.Requester{}
	}
	return policy.Requester{
		SenderID: session.SecurityClaim.SenderID,
		Platform: session.SecurityClaim.Channel,
	}
}
