// Code organization: part of package agent, split from loop_act_guards.go by responsibility to honor
// the ~500-line cap. loop_act_guards.go holds the PRE-execution guards that decide whether a tool
// call runs at all; this file holds the POST-execution path: normalizing the result, scanning it for
// injection, and recording the success.
package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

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
//
// The phrase scan runs first, on the raw text, so its patterns see the content as the tool returned it.
// The forged-marker strip (stripForgedFrameworkMarkers) then runs whether or not a detector is set.
// The provenance envelope is added later, at request time (see untrusted_output.go).
func (l *Loop) scanAndDefendToolOutput(ctx context.Context, session *Session, execToolName, output string) string {
	return stripForgedFrameworkMarkers(ctx, execToolName, l.scanToolOutputForInjection(ctx, session, execToolName, output))
}

// scanToolOutputForInjection is the L4 phrase scan and mid-turn defense described on scanAndDefendToolOutput.
func (l *Loop) scanToolOutputForInjection(ctx context.Context, session *Session, execToolName, output string) string {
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

// browserReadPageToolName is the native page-read tool. A successful read re-assigns element refs and
// therefore invalidates ref-based replay identity (see resetBrowserReplayTracking).
const browserReadPageToolName = "browser_read_page"

// bashToolName is the bash tool. Its replay fingerprint is "bash:" plus the argument shape.
const bashToolName = "bash"

// resetOtherBashReplayTracking drops in-turn replay-success entries for every bash command but
// keep. A bash command reads state that other commands change: `cat f` after `cmd > f` reads a new
// file, so the earlier `cat f` success must not block it (turn 5eb5278d blocked it twice). An
// immediate repeat, with no other command between, keeps its entry and stays blocked.
func (l *Loop) resetOtherBashReplayTracking(keep string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.successfulCalls {
		if k != keep && strings.HasPrefix(k, bashToolName+":") {
			delete(l.successfulCalls, k)
		}
	}
}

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
	// The model sees the notice; the tool execution record below keeps the raw output.
	// Bound first: a successful result is the one that is large, and the error path alone bounded it.
	if agenttools.IsReadOnlyExploration(execToolName) {
		l.recordReadOnlyArgs(execToolName, execArgs)
	}
	modelOutput := l.noticeUnchangedResult(ctx, execToolName,
		l.boundToolResultForContext(ctx, session, execToolName, result.Output, false))
	// A tool that reports its own failure ran without a Go error, but its output is no evidence. It
	// must reach the session as a failed call, because the fallback, the elision note and the denial
	// summary read ToolFailed. ghola's usage text became a reply this way (turn 58dbe809, 2026-12-05).
	// Partial and unconfirmed calls may have taken effect, so they stay unmarked.
	reportedFailure := result.Outcome == agenttools.OutcomeFailed

	if len(result.ContentParts) > 0 {
		// A tool that produced perceivable media (e.g. camera_capture) carries it into
		// the model's context as canonical content parts, the same representation a
		// user-sent image has, instead of a text reference the model cannot see.
		session.AddToolResultWithContentParts(tc.ID, execToolName, modelOutput, result.Metadata, result.ContentParts, reportedFailure)
	} else {
		session.AddToolResultWithMetadata(tc.ID, execToolName, modelOutput, result.Metadata, reportedFailure)
	}
	if agenttools.TaintsTurn(execToolName) || result.OutsideAuthor {
		session.MarkOutsideAuthor(tc.ID)
	}
	// The SUCCESS path reclaims superseded reads too. It did not until 2026-08-10, which is why the
	// compaction had never executed: its only hook was on the error path. See reclaimSupersededReads.
	l.reclaimSupersededReads(ctx, session, execToolName, false)
	if agenttools.RequiresReplayProtectionForCall(execToolName, execArgs) {
		successFingerprint := agenttools.ReplayFingerprintForResult(execToolName, execArgs, result.Metadata)
		key := successFingerprint.Key
		if key == "" {
			key = replayFingerprint.Key
		}
		l.mu.Lock()
		l.successfulCalls[key]++
		l.mu.Unlock()
		if execToolName == bashToolName {
			l.resetOtherBashReplayTracking(key)
		}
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
	if reportedFailure {
		l.noteToolError(execToolName)
	} else {
		l.resetToolErrorStreak(execToolName)
	}
	l.noteToolOutcome(session, tc, execToolName, result)
	l.recordToolExecution(ctx, ToolExecutionRecord{
		TurnID:               core.TurnIDFromCtx(ctx),
		ToolCallID:           tc.ID,
		ToolName:             execToolName,
		Input:                execArgs,
		Output:               result.Output,
		Status:               toolExecutionStatus(result),
		DurationMs:           toolDuration,
		ErrorStreak:          l.currentToolErrorStreak(execToolName),
		ExplorationStreak:    l.currentReadOnlyExplorationStreak(),
		StreakGuardExemption: streakGuardExemptionReason(session, execToolName),
		RecalledMemories:     agenttools.ParseRecalledMemoryOrigins(result.Metadata),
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
