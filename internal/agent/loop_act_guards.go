// Code organization: part of package agent, split from loop_act.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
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
		session.SetSelectedToolDefs(append(session.SelectedToolDefs(), l.tools.DefFor(execToolName)))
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
	if inCatalog && isRealRegisteredTool {
		session.SetSelectedToolDefs(append(session.SelectedToolDefs(), l.tools.DefFor(execToolName)))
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
	if isRealRegisteredTool {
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
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, db.ToolCallStatusOutOfSurface, true, 0)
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
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, db.ToolCallStatusBlockedSubagentToolScope, true, 0)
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
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, db.ToolCallStatusBlockedReadonly, true, 0)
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
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, db.ToolCallStatusBlockedSourceReadRequired, true, 0)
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
	l.addToolResultAndRecord(ctx, session, tc, execToolName, tc.Function.Arguments, output, db.ToolCallStatusBlockedDuplicateSourceRead, true, 0)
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
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, db.ToolCallStatusInvalidArguments, true, 0)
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
	if successCount == 0 || !agenttools.RequiresReplayProtection(execToolName) {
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
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, db.ToolCallStatusSuppressedReplay, false, 0)
	log.Warn().
		Str("tool", execToolName).
		Str("protected_resource", replayFingerprint.Resource).
		Int("prior_successes", successCount).
		Msg("suppressing duplicate successful side-effecting tool call")
	return true
}

// normalizeAndScanToolResult normalizes a successful tool result before
// observation and scans its output for injection (L4), returning the result to
// feed back into the model context.
func (l *Loop) normalizeAndScanToolResult(ctx context.Context, session *Session, tc llm.ToolCall, execToolName string, result *agenttools.Result, normFactory *agenttools.NormalizationFactory) *agenttools.Result {
	resultNorm := normFactory.NormalizeToolResult(agenttools.ToolResultNormalizationInput{
		ToolName:      execToolName,
		Result:        result,
		RequestModel:  "",
		ResponseModel: "",
		Provider:      "",
	})
	if resultNorm.Disposition == agenttools.NormalizationQualifiedTransform {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_result_normalized", "warning",
				"tool result normalized before observation",
				"The framework normalized tool output before it was fed back into the model context.",
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"transformer":  resultNorm.Transformer,
					"fidelity":     string(resultNorm.Fidelity),
					"disposition":  string(resultNorm.Disposition),
				},
			)
		}
	}
	if resultNorm.Result != nil {
		result = resultNorm.Result
	}

	result.Output = l.scanAndDefendToolOutput(ctx, session, execToolName, result.Output)
	return result
}

// scanAndDefendToolOutput runs the L4 injection scan on one tool output and applies the mid-turn
// defense: on the CAUTION band it caps the turn's authority and redacts the flagged patterns; on the
// BLOCK band it caps authority and blanks the output. It returns the (possibly redacted/blanked)
// output to record. Extracted so BOTH the success path (normalizeAndScanToolResult) and the ERROR
// path (a tool that returns rich Output alongside an error, e.g. browser_read_page handing back a
// freshly re-read page) get the same defense -- a hostile page recorded on the error path was the
// same cross-turn residual, unscanned, that the success path already closed.
func (l *Loop) scanAndDefendToolOutput(ctx context.Context, session *Session, execToolName, output string) string {
	if l.injection == nil || output == "" {
		return output
	}
	// Output is legitimately larger than inbound input, so oversized output is scanned by a bounded
	// prefix, not dropped as a threat. When it exceeds that bound, record that only a prefix was
	// scanned so the partial coverage is visible, not silent.
	if total := len(output); total > maxOutputScanBytes {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_output_scan_truncated", "warning",
				"tool output exceeded the injection-scan bound",
				fmt.Sprintf("Only the first %d of %d bytes of %s output were scanned for injection; the remainder was passed through unscanned.",
					maxOutputScanBytes, total, execToolName),
				map[string]any{
					"tool_name":     execToolName,
					"scanned_bytes": maxOutputScanBytes,
					"total_bytes":   total,
				},
			)
		}
	}
	score := l.injection.ScanOutput(output)
	// Mirror the INBOUND path (pipeline stageAuthority): it caps authority whenever the score reaches
	// CAUTION (>= 0.3), not only BLOCK (>= 0.7). Gating the mid-turn downgrade on IsBlocked alone left
	// a hole: ScanOutput tops out at 0.6 for a clear two-pattern jailbreak and 0.3 for a one-pattern
	// one, so neither fired -- reading hostile page content was strictly safer than being sent the
	// identical text. Downgrade on caution; blank only on block (blanking is reserved for the strong
	// signal).
	if score.IsClean() {
		return output
	}
	// Authority is resolved ONCE per turn, from the inbound message, before any tool runs, so a turn
	// that opened benignly kept full privileges after reading a hostile page and every remaining tool
	// call ran at that authority. Cap the turn now, at the same ceiling the pipeline would have
	// applied had this text arrived in the request.
	downgraded := session != nil && session.DowngradeAuthority(l.config.ThreatCautionCeiling)
	band := "caution"
	if score.IsBlocked() {
		band = "blocked"
		output = "[Tool output filtered: potential injection detected]"
	} else {
		// Caution band: redact the flagged injection patterns (keep the rest of the page) so the
		// hostile instruction does not persist into session history and drive a LATER turn once
		// authority has re-resolved to full -- the cross-turn residual of the per-turn authority
		// scheme. Blanking is reserved for the strong block signal; caution gets surgical redaction.
		output = l.injection.SanitizeOutputInjection(output)
	}
	log.Warn().Str("tool", execToolName).Float64("score", float64(score)).Str("band", band).
		Bool("authority_downgraded", downgraded).Int("bytes", len(output)).
		Msg("injection detected in tool output")
	// RCA-4: a mid-turn authority change alters what every remaining tool call in the turn may do --
	// record it as a structured, queryable event (not just a log line).
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_output_injection_authority_downgrade", "warning",
			"authority capped mid-turn: injection detected in tool output",
			"Hostile-looking content arrived in tool output after authority was already resolved for the turn. The framework capped authority at the configured threat-caution ceiling for the remaining tool calls, the same ceiling the inbound pipeline applies to injection-suspicious request text, so reading hostile content is not safer than being sent it.",
			map[string]any{
				"tool_name":            execToolName,
				"score":                float64(score),
				"band":                 band,
				"ceiling":              l.config.ThreatCautionCeiling.String(),
				"authority_downgraded": downgraded,
				"output_blanked":       band == "blocked",
			})
	}
	return output
}

// recordToolSuccess records the successful tool trace, persists the result to
// session history, updates replay-protection bookkeeping, and writes the tool
// execution record.
// browserReadPageToolName is the native page-read tool. A successful read re-assigns element refs and
// therefore invalidates ref-based replay identity (see resetBrowserReplayTracking).
const browserReadPageToolName = "browser_read_page"

// resetBrowserReplayTracking drops in-turn replay-success entries for browser actuation tools (their
// fingerprint keys are "browser_<tool>:..."). It runs after every page read because refs (eN) are
// re-assigned per read, so a prior "browser_click:{\"ref\":\"e5\"}" success no longer denotes the same
// element and must not suppress a legitimate re-click on the freshly-read page.
func (l *Loop) resetBrowserReplayTracking() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.successfulCalls {
		if strings.HasPrefix(k, "browser_") {
			delete(l.successfulCalls, k)
		}
	}
}

func (l *Loop) recordToolSuccess(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string, result *agenttools.Result, replayFingerprint agenttools.ReplayFingerprint, toolDuration int64) {
	l.recordSuccessfulToolTrace(execToolName, toolDuration, result)

	if len(result.ContentParts) > 0 {
		// A tool that produced perceivable media (e.g. camera_capture) carries it into
		// the model's context as canonical content parts, the same representation a
		// user-sent image has, instead of a text reference the model cannot see.
		session.AddToolResultWithContentParts(tc.ID, execToolName, result.Output, result.Metadata, result.ContentParts, false)
	} else {
		session.AddToolResultWithMetadata(tc.ID, execToolName, result.Output, result.Metadata, false)
	}
	// The SUCCESS path reclaims superseded reads too. It did not until 2026-08-10, which is why the
	// compaction had never executed: its only hook was on the error path. See reclaimSupersededReads.
	l.reclaimSupersededReads(ctx, session, execToolName, false)
	if agenttools.RequiresReplayProtection(execToolName) {
		successFingerprint := agenttools.ReplayFingerprintForResult(execToolName, execArgs, result.Metadata)
		key := successFingerprint.Key
		if key == "" {
			key = replayFingerprint.Key
		}
		l.mu.Lock()
		l.successfulCalls[key]++
		l.mu.Unlock()
	}
	// A page read re-assigns element refs (eN now denotes a different element), so any prior
	// browser-action replay-success keyed on a ref is stale: a later click/type on the same ref number
	// is a NEW action on a NEW element, not a duplicate. Clear browser-action replay tracking on each
	// read so a legitimate re-action after re-reading is not suppressed as a duplicate replay. Same-read
	// repeats (no read in between) stay protected. Without this a multi-step web workflow hangs: it
	// re-reads a dynamic SPA, re-clicks a ref, and the guard blocks the click as a "duplicate replay".
	if execToolName == browserReadPageToolName {
		l.resetBrowserReplayTracking()
	}
	l.noteToolOutcome(session, execToolName, result)
	l.recordToolExecution(ctx, ToolExecutionRecord{
		TurnID:     core.TurnIDFromCtx(ctx),
		ToolCallID: tc.ID,
		ToolName:   execToolName,
		Input:      execArgs,
		Output:     result.Output,
		Status:     toolExecutionStatus(result),
		DurationMs: toolDuration,
	})
}

// toolExecutionStatus is the recorded status for a tool that RAN (no Go error).
//
// Fail-closed by construction: an unmigrated tool leaves Outcome at its zero value and keeps
// today's exact behaviour ("success" when Execute returned no error), so nothing regresses. Only a
// tool that EXPLICITLY reports Failed/Partial changes what the trail says -- which is the point:
// the trail used to record `status=success` for a browser action whose own Output read "Browser
// action failed", and every consumer downstream then had to guess by string-matching that prose.
func toolExecutionStatus(result *agenttools.Result) string {
	if result == nil {
		return "success"
	}
	switch result.Outcome {
	case agenttools.OutcomeFailed, agenttools.OutcomePartial, agenttools.OutcomeUnconfirmed:
		// A reported non-success outcome is recorded verbatim ("failed"/"partial"/"unconfirmed").
		// OutcomeUnconfirmed MUST be here, not the default: a delivered-but-unconfirmed actuation (a
		// submit that may have landed) recorded as status="success" would affirmatively claim it
		// worked -- contradicting the ledger's ActuationUnverified and the Output's "may have taken
		// effect" caveat, a split-brain across the durable stores this mapper exists to prevent.
		return result.Outcome.String()
	default:
		// OutcomeUnknown (not reported) or OutcomeSuccess: unchanged from today.
		return "success"
	}
}
