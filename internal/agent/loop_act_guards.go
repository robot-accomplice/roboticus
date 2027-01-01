// Code organization: part of package agent, split from loop_act.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
)

// blockToolNotOnSurface rejects a tool call when the resolved tool is not on
// the selected tool surface for this turn, enumerating the available tools so a
// weaker model can pivot. Returns true when the call was handled (skip it).
//
// Enumerate the on-surface tools so a weaker model pivots to an available
// equivalent instead of dead-ending. Manual exercise 2026-06-10:
// deepseek-v4-flash reached for `bash` to list a vault directory, got a bare
// "not on the surface" rejection, and gave up — while `list_directory` was
// pinned and ready. A bare rejection tells the model nothing to pivot to;
// listing the surface lets it recover.
func (l *Loop) blockToolNotOnSurface(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string) bool {
	if toolAllowedForTurnSurface(session, execToolName) {
		return false
	}
	// An operator-approved resumed call (yield-resume) must run regardless of surface pruning:
	// its authorization is the approval, and the empty-content resume turn may have dropped the
	// gated tool from both surface and catalog. Surface it and proceed to policy + execution.
	if strings.HasPrefix(tc.ID, ResumeToolCallIDPrefix) && l.tools != nil && l.tools.Get(execToolName) != nil {
		hydrateTurnSurface(ctx, session, "yield_resume",
			append(session.SelectedToolDefs(), l.tools.DefFor(execToolName)))
		return false
	}
	isRealRegisteredTool := l.tools != nil && l.tools.Get(execToolName) != nil
	// Rule 14: distinguish "the tool was in the catalog band (discoverable; the model
	// should have hydrated it via request_tools) but not on the surface" from "truly
	// absent" — the single most important distinction for a capability-denial RCA
	// (shaping bug vs pruner bug), previously unrecoverable from recorded state.
	inCatalog := false
	for _, n := range session.CatalogToolNames() {
		if strings.EqualFold(n, execToolName) {
			inCatalog = true
			break
		}
	}
	// AUTO-HYDRATE (v1.3.10): a real registered tool in the CATALOG band is one the
	// model is ALREADY ALLOWED to use — it just skipped the request_tools hydration
	// ceremony a weak local model cannot reliably perform (Duncan session: the model
	// called read_inbox/obsidian_write directly, got "not on the selected surface",
	// and narrated that block as a capability denial instead of retrying). The
	// deliberate direct call IS the hydration request: surface the tool and let the
	// call PROCEED to policy enforcement (loop_act runs enforceToolPolicy next) and
	// execution, rather than hard-blocking. Grants nothing new — the catalog is the
	// allowed-after-hydration band and authority/risk are still enforced downstream —
	// it only removes the two-step ceremony and the excuse-inducing block message.
	// Off-catalog / unknown calls fall through to the block + widen-retry below.
	//
	// A FROZEN persona surface that does not carry request_tools refuses the hydration
	// (KOP-419, surfaceWidenAllowed). The catalog band is the whole registry, so without
	// that gate auto-hydrate could widen any frozen surface to any registered tool, and
	// the widened set is what the next think pass renders. Record the refusal: a
	// capability-denial RCA must be able to tell an operator-sealed surface from a pruner
	// accident, and the two produce the same block message.
	if inCatalog && isRealRegisteredTool && !surfaceWidenAllowed(session) {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_surface_widen_refused", "warn",
				"frozen surface refused a catalog hydration",
				"The model directly called a tool that is in the catalog but not on this persona's frozen tool surface. The operator's OS.toml [toolset] did not include request_tools, so the surface is sealed and the call was blocked instead of widening the surface.",
				map[string]any{"tool_name": execToolName, "site": "auto_hydrate"})
		}
	} else if inCatalog && isRealRegisteredTool {
		hydrateTurnSurface(ctx, session, "auto_hydrate",
			append(session.SelectedToolDefs(), l.tools.DefFor(execToolName)))
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_auto_hydrated", "info",
				"catalog tool auto-hydrated on direct call",
				"The model directly called a hydratable catalog tool without the request_tools step; the framework surfaced it and let the call proceed (still subject to tool policy) so a weak model is not dead-ended on the two-step hydration ceremony.",
				map[string]any{"tool_name": execToolName})
		}
		return false
	}
	l.resetReadOnlyExploration()
	// A REAL registered tool the model deliberately called but the embedding pruner
	// dropped from BOTH surface and catalog is the genuine "selected surface was
	// insufficient" signal the design's Expanded() widening valve exists for. Record
	// it so the pipeline drives an envelope-widening retry whose next surface includes
	// the tool. An unknown / spurious call (Get == nil) is NOT recorded — it keeps the
	// plain block + available-tools enumeration so a weaker model pivots to a real
	// equivalent.
	//
	// A FROZEN surface does not arm the retry (KOP-419). The widen re-runs
	// applyToolPolicy, which takes the persona branch again and reinstalls the same
	// surface, so the retry cannot expose the tool. It only buys a second round trip to
	// the model for a guaranteed-identical result. On a frozen surface an absent tool is
	// a configuration fact, which pinToolForPhase already states for the framework side.
	if isRealRegisteredTool && !surfaceIsFrozen(session) {
		session.NoteOffSurfaceRealToolBlocked(execToolName)
	}
	output := fmt.Sprintf("[Tool %s rejected]: this tool is not on the selected tool surface for this turn.", tc.Function.Name)
	if avail := selectedToolNamesForTurnSurface(session); len(avail) > 0 {
		output += " Use one of the tools available this turn instead: " + strings.Join(avail, ", ") + "."
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_blocked", "error",
			"tool call blocked outside the selected tool surface",
			"The framework rejected a tool call because the model asked for a tool that was not on the selected tool surface for this turn.",
			map[string]any{
				"tool_call_id":           tc.ID,
				"tool_name":              tc.Function.Name,
				"reason_code":            "tool_not_selected",
				"real_registered_tool":   isRealRegisteredTool,
				"surface_widen_signaled": isRealRegisteredTool,
				"in_catalog":             inCatalog,
			},
		)
	}
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, ledgervocab.ToolCallStatusOutOfSurface, true, 0)
	return true
}

// blockToolNotAllowedForSubagent refuses a call to a tool outside the running subagent's
// allow-list (KOP-325). Returns true when the call was handled (skip it).
//
// This is the ENFORCEMENT layer; the daemon also trims the offered tool defs, but a model can
// still name a tool it was never shown, so exposure alone is not a boundary.
//
// An operator-approved resumed call (ResumeToolCallIDPrefix) is NOT exempt, unlike in
// blockToolNotOnSurface: an approval authorises one call of a tool the subagent may use, it does
// not widen the subagent's scope.
//
// Fails CLOSED: if the scope cannot be resolved the call is refused and the lookup error is
// recorded, because treating an unreadable scope as "unscoped" would silently grant every tool.
func (l *Loop) blockToolNotAllowedForSubagent(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string) bool {
	scope, err := l.resolveSubagentToolScope(ctx, session.AgentID)
	reason := "tool_not_in_subagent_allow_list"
	detail := ""
	switch {
	case err != nil:
		reason = "subagent_scope_unresolved"
		detail = err.Error()
	case scope.allowed == nil:
		return false
	default:
		if _, ok := scope.allowed[execToolName]; ok {
			return false
		}
	}
	l.resetReadOnlyExploration()
	output := subagentScopeRefusal(tc.Function.Name)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_blocked", "error",
			"tool call blocked outside the subagent tool allow-list",
			"The framework refused a tool call because the running subagent's tool allow-list does not include the tool (or the allow-list could not be read).",
			map[string]any{
				"tool_call_id": tc.ID,
				"subagent":     session.AgentID,
				"tool_name":    execToolName,
				"arguments":    tc.Function.Arguments,
				"reason_code":  reason,
				"error":        detail,
				"resumed_call": strings.HasPrefix(tc.ID, ResumeToolCallIDPrefix),
			},
		)
	}
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, ledgervocab.ToolCallStatusBlockedSubagentToolScope, true, 0)
	return true
}

// blockMutatingToolUnderReadOnly blocks any state-changing tool when the turn
// runs under an approved read-only agency action. Returns true when handled.
//
// This turn is an approved read-only agency action (observe/summarize/
// diagnose). Block any state-changing tool authoritatively — the policy
// approved a read-only intent, not arbitrary action. RCA 2026-06-09: a
// 'summarize' approval reached orchestrate-subagents and retry-task and spawned
// three self-funding workflows. This is the execution-layer backstop; even a
// tool loaded via request_tools is caught here.
func (l *Loop) blockMutatingToolUnderReadOnly(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string) bool {
	if !mutatingToolBlockedUnderReadOnlySurface(session, execToolName) {
		return false
	}
	l.resetReadOnlyExploration()
	output := fmt.Sprintf("[Tool %s rejected]: this autonomous action is approved only for read-only work (observe/summarize/diagnose). It must not call tools that change state. Complete the task using read-only tools and report your findings; do not create tasks, delegate, schedule, or write.", execToolName)
	if avail := selectedToolNamesForTurnSurface(session); len(avail) > 0 {
		output += " Read-only tools available this turn: " + strings.Join(avail, ", ") + "."
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_blocked", "error",
			"state-changing tool blocked under read-only agency action",
			"The framework blocked a tool that makes execution progress because the turn runs under a read-only agency action class (observe/summarize/diagnose).",
			map[string]any{
				"tool_call_id": tc.ID,
				"tool_name":    execToolName,
				"reason_code":  "mutating_tool_blocked_readonly_action",
			},
		)
	}
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, ledgervocab.ToolCallStatusBlockedReadonly, true, 0)
	return true
}

// blockArtifactWriteBeforeSourceRead enforces that a web-sourced artifact-write
// turn collects source-read evidence first. Returns true when handled.
func (l *Loop) blockArtifactWriteBeforeSourceRead(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string) bool {
	if !shouldBlockArtifactWriteBeforeSourceRead(session, execToolName) {
		return false
	}
	sourceTools := selectedWebReadToolNamesForTurnSurface(session)
	if sourceTools == "" {
		sourceTools = "the selected source-read tool"
	}
	output := fmt.Sprintf("[Tool %s rejected]: this web-sourced artifact-writing turn must collect successful source-read evidence first; continue by calling %s with the operator-provided source URL", execToolName, sourceTools)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_blocked", "warning",
			"artifact write blocked before source-read proof",
			"The framework enforced source-read before artifact-write proof for a web-sourced artifact turn.",
			map[string]any{
				"tool_call_id": tc.ID,
				"tool_name":    execToolName,
				"source_tools": sourceTools,
			},
		)
	}
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, ledgervocab.ToolCallStatusBlockedSourceReadRequired, true, 0)
	return true
}

// blockRedundantSourceReadForArtifactWrite stops repeated source-read churn
// after source evidence exists, directing the turn to the artifact-write tool.
// Returns true when handled.
func (l *Loop) blockRedundantSourceReadForArtifactWrite(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string) bool {
	if !shouldBlockRedundantSourceReadForArtifactWrite(session, execToolName) {
		return false
	}
	writeTools := selectedArtifactWriteToolNamesForTurnSurface(session)
	if writeTools == "" {
		writeTools = "the selected artifact-writing tool"
	}
	output := fmt.Sprintf("[Tool %s rejected]: source-read evidence has already been collected for this artifact-writing turn; continue by calling %s and finalize only from typed artifact-write proof", execToolName, writeTools)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_blocked", "warning",
			"duplicate source-read blocked before artifact write",
			"The framework stopped repeated source-read churn after successful source evidence and directed the turn to the selected artifact-write tool.",
			map[string]any{
				"tool_call_id": tc.ID,
				"tool_name":    execToolName,
				"write_tools":  writeTools,
			},
		)
	}
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, ledgervocab.ToolCallStatusBlockedDuplicateSourceRead, true, 0)
	return true
}

// blockMutationContract rejects a state-changing tool call whose required
// payload is not grounded in the operator request or recent session context.
// Returns true when handled.
func (l *Loop) blockMutationContract(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	output, blocked := validateMutationToolContract(execToolName, execArgs, session)
	if !blocked {
		return false
	}
	l.resetReadOnlyExploration()
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_contract_blocked", "warning",
			"state-changing tool call blocked by mutation contract",
			"The framework rejected a state-changing tool call whose required payload was not grounded in the operator request or recent session context.",
			map[string]any{
				"tool_call_id": tc.ID,
				"tool_name":    execToolName,
				"reason_code":  "ungrounded_mutation_payload",
			},
		)
	}
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, ledgervocab.ToolCallStatusInvalidArguments, true, 0)
	return true
}

// suppressDuplicateReplay blocks a repeated side-effecting tool call after an
// earlier success to avoid replaying non-idempotent work. Returns true when the
// call was suppressed.
func (l *Loop) suppressDuplicateReplay(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string, replayFingerprint agenttools.ReplayFingerprint) bool {
	l.mu.Lock()
	successCount := l.successfulCalls[replayFingerprint.Key]
	l.mu.Unlock()
	if historyCount := successfulReplayCount(session, execToolName, replayFingerprint); historyCount > successCount {
		successCount = historyCount
	}
	if successCount == 0 || !agenttools.RequiresReplayProtectionForCall(execToolName, execArgs) {
		return false
	}
	output := fmt.Sprintf("[Tool %s suppressed]: duplicate replay of a successful side-effecting call was blocked to avoid repeating non-idempotent work", execToolName)
	replayReason := "a prior successful execution made the duplicate call replay-risky"
	if replayFingerprint.Resource != "" {
		replayReason = fmt.Sprintf("a prior successful execution already mutated %s in this turn", replayFingerprint.Resource)
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.IncrementSummaryCounter("replay_suppression_count", 1)
		obs.RecordEvent("tool_call_replay_suppressed", "warning",
			"duplicate side-effecting tool replay suppressed",
			"The framework blocked a repeated side-effecting tool call after an earlier success to avoid replaying non-idempotent work.",
			map[string]any{
				"tool_call_id":         tc.ID,
				"tool_name":            execToolName,
				"prior_success_count":  successCount,
				"requires_protection":  true,
				"replay_policy_source": "tool_semantics",
				"protected_resource":   replayFingerprint.Resource,
				"replay_fingerprint":   replayFingerprint.Key,
				"reason":               replayReason,
			},
		)
	}
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, ledgervocab.ToolCallStatusSuppressedReplay, false, 0)
	log.Warn().
		Str("tool", execToolName).
		Str("protected_resource", replayFingerprint.Resource).
		Int("prior_successes", successCount).
		Msg("suppressing duplicate successful side-effecting tool call")
	return true
}
