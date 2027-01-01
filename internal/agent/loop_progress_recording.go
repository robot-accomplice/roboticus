// Code organization: part of package agent, split from loop_progress.go (~500-line cap):
// loop detection, tool execution recording, error streaks, and context-window helpers.
package agent

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)


// detectLoop checks if the same tool+params has been called repeatedly.
func (l *Loop) detectLoop(toolName, params string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	call := recentCall{tool: toolName, params: params}
	l.recentCalls = append(l.recentCalls, call)

	// Keep only the window.
	if len(l.recentCalls) > l.config.LoopWindow {
		l.recentCalls = l.recentCalls[len(l.recentCalls)-l.config.LoopWindow:]
	}

	// All entries in window must match for loop detection.
	if len(l.recentCalls) < l.config.LoopWindow {
		return false
	}

	first := l.recentCalls[0]
	for _, c := range l.recentCalls[1:] {
		if c.tool != first.tool || c.params != first.params {
			return false
		}
	}
	return true
}

func (l *Loop) recordToolExecution(ctx context.Context, rec ToolExecutionRecord) {
	if rec.ToolName == "" {
		return
	}
	// PII/secret-safe persistence (D2): tool INPUT is an audit field, never replayed, so scrub
	// credential shapes and registered operator literals out of it before it reaches durable storage
	// (state.db tool_calls) — the tool already ran with the real args; only the recorded copy is redacted.
	rec.Input = agenttools.RedactToolInput(rec.Input)
	obs := llm.InferenceObserverFromContext(ctx)
	if obs != nil {
		obs.IncrementSummaryCounter("tool_call_count", 1)
		// TIMED, not a bare milestone: a milestone's duration is the gap since the previous
		// event ended, which for this event would be the tool's OWN execution time -- work the
		// framework waited on, not work it did. Anything summing duration_ms by event_type (the
		// soak harness derives framework latency exactly that way) would then bill tool time to
		// the framework, or, when the gap collapses to zero, report a tool that took no time at
		// all. Stamping the measured elapsed here keeps one meaning for duration_ms -- the cost
		// of the work this event reports -- and makes the NEXT milestone's gap start from the
		// tool's end, so the dispatch overhead around it still lands on the framework.
		obs.RecordTimedEvent("tool_call_finished", rec.Status,
			"tool execution recorded",
			"A tool call finished for this turn.",
			time.Now().Add(-time.Duration(rec.DurationMs)*time.Millisecond), "",
			toolFinishedEventDetails(rec),
		)
	}
	if l.recorder == nil {
		return
	}
	if err := l.recorder.RecordToolExecution(ctx, rec); err != nil {
		// Fail-loud: a lost tool_calls row silently undercounts tool-call metrics
		// (Rule 14 / no-silent-failures). Surface it in the turn's diagnostic trail,
		// not only in a log line, so the recording gap is reconstructable from state.
		log.Warn().Err(err).Str("tool", rec.ToolName).Str("turn", rec.TurnID).Msg("failed to persist tool execution record")
		if obs != nil {
			obs.RecordEvent("tool_call_record_persist_failed", "error",
				"tool execution record failed to persist",
				"A completed tool call could not be saved, so tool-call metrics may undercount for this turn.",
				map[string]any{
					"tool_call_id": rec.ToolCallID,
					"tool_name":    rec.ToolName,
					"status":       rec.Status,
					"error":        err.Error(),
				},
			)
		}
	}
}

func (l *Loop) addToolResultAndRecord(ctx context.Context, session *Session, tc llm.ToolCall, toolName, input, output, status string, isError bool, durationMs int64) {
	// Bound EVERY tool's result, not one tool by name. The read_page compaction below is a smarter,
	// ref-aware specialization; this is the general policy whose absence let a 256 KiB http_fetch
	// result -- 33x the read_page result that earned that bespoke fix -- into context ten times.
	output = l.boundToolResultForContext(ctx, session, toolName, output, isError)
	// The typed status travels with the result. Every enforcement site above already computed it
	// (denied, denied_sandbox, blocked_*, out_of_surface, invalid_arguments, ...); dropping it here
	// is what forced the guard chain to recover a denial by matching phrases in the output.
	session.AddToolResultWithStatus(tc.ID, toolName, output, status, isError)
	l.reclaimSupersededReads(ctx, session, toolName, isError)
	l.recordToolExecution(ctx, ToolExecutionRecord{
		TurnID:               core.TurnIDFromCtx(ctx),
		ToolCallID:           tc.ID,
		ToolName:             toolName,
		Input:                input,
		Output:               output,
		Status:               status,
		DurationMs:           durationMs,
		ErrorStreak:          l.currentToolErrorStreak(toolName),
		ExplorationStreak:    l.currentReadOnlyExplorationStreak(),
		StreakGuardExemption: streakGuardExemptionReason(session, toolName),
	})
}

const maxConsecutiveToolErrors = 5

func (l *Loop) noteToolError(toolName string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ranTools == nil {
		l.ranTools = make(map[string]bool)
	}
	l.ranTools[strings.ToLower(strings.TrimSpace(toolName))] = true
	if l.consecutiveToolErrors == nil {
		l.consecutiveToolErrors = make(map[string]int)
	}
	l.consecutiveToolErrors[toolName]++
	return l.consecutiveToolErrors[toolName]
}

func (l *Loop) markHydratedTools(names []string) {
	if len(names) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hydratedTools == nil {
		l.hydratedTools = make(map[string]bool, len(names))
	}
	for _, n := range names {
		if key := strings.ToLower(strings.TrimSpace(n)); key != "" {
			l.hydratedTools[key] = true
		}
	}
}

func (l *Loop) isFirstCallToHydratedTool(toolName string) bool {
	key := strings.ToLower(strings.TrimSpace(toolName))
	if key == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hydratedTools[key] && !l.ranTools[key]
}

func (l *Loop) resetToolErrorStreak(toolName string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.consecutiveToolErrors, toolName)
}

func (l *Loop) currentToolErrorStreak(toolName string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.consecutiveToolErrors[toolName]
}

func (l *Loop) exceededConsecutiveToolErrors() (string, int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for toolName, count := range l.consecutiveToolErrors {
		if count >= maxConsecutiveToolErrors {
			return toolName, count, true
		}
	}
	return "", 0, false
}

// boundToolResultForContext applies the per-result context budget to any tool's output, parking the
// overflow so it stays retrievable. Returns what the model should see.
//
// An ERROR result is never bounded: error text is short by nature, and it is the one output whose
// tail (the actual cause) matters more than its head. Trimming a failure to make room would hide
// the reason the turn is in trouble.
func (l *Loop) boundToolResultForContext(ctx context.Context, session *Session, toolName, output string, isError bool) string {
	if isError || l.config.ToolResultContextTokens < 0 {
		return output
	}
	budget := ToolResultTokenBudget(l.config.ToolResultContextTokens, l.modelContextWindow())
	bounded, overflow := BoundToolResultToTokens(output, budget)
	if overflow == "" {
		return output
	}

	reference := ""
	if l.overflowParker != nil {
		ref, err := l.overflowParker.ParkToolOverflow(ctx, session.ID, toolName, overflow)
		if err != nil {
			// Fail LOUD in the record but keep the turn running on the bounded head: losing the
			// overflow degrades the answer, while aborting the turn loses it outright.
			log.Warn().Err(err).Str("tool", toolName).Int("overflow_bytes", len(overflow)).
				Msg("could not park oversized tool output; the remainder is unavailable to this turn")
		} else {
			reference = ref
		}
	}

	// Record it: a mid-turn context mutation an RCA must be able to see, for the same reason the
	// read_page compaction records one ("why did the answer miss what was on page 3?").
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_result_bounded", "info",
			"an oversized tool result was bounded and its remainder parked",
			"The tool returned more than one result's share of the model's context. The framework kept the head, parked the remainder on the task scratchpad, and told the agent where to read it, so the content is neither lost nor re-fetched at full size.",
			map[string]any{
				"tool": toolName, "budget_tokens": budget, "total_bytes": len(output), "kept_bytes": len(bounded),
				"overflow_bytes": len(overflow), "reference": reference,
			})
	}
	return bounded + ToolOverflowNotice(toolName, len(bounded), len(overflow), reference)
}

// modelContextWindow is the resolved model's input window, or 0 when unknown. One accessor because
// two callers now need it -- compaction's keep-text policy and the per-tool admission bound -- and a
// duplicated nil-check is how they drift apart.
func (l *Loop) modelContextWindow() int {
	if l.context == nil {
		return 0
	}
	return l.context.ModelContextWindow()
}

// modelContextWindowSource mirrors modelContextWindow for the window's provenance.
func (l *Loop) modelContextWindowSource() string {
	if l.context == nil {
		return ""
	}
	return l.context.ModelContextWindowSource()
}

// modelContextWindowRoute mirrors modelContextWindow for the spec the window was resolved for.
func (l *Loop) modelContextWindowRoute() string {
	if l.context == nil {
		return ""
	}
	return l.context.ModelContextWindowRoute()
}

// sidecarCtxSize mirrors modelContextWindow for the bundled chat host's --ctx-size.
func (l *Loop) sidecarCtxSize() int {
	if l.context == nil {
		return 0
	}
	return l.context.SidecarCtxSize()
}

// toolFinishedEventDetails builds the tool_call_finished payload. A FAILED call additionally
// carries the arguments it was given and the reason it refused.
//
// Those two fields were absent, and their absence made a release-blocking defect undiagnosable.
// Measured 2026-08-04: every failing write_file on the Qwen2.5-Coder-7B CODING rows recorded
// exactly {"duration_ms":1,"status":"error","tool_call_id":...,"tool_name":"write_file"} -- so the
// path the model tried to write, and the sandbox's reason for refusing it, existed nowhere. The
// only substantive account left was the MODEL's: "It seems there's a configuration issue with the
// allowed_paths setting". That narration is not evidence, and it misdirected the diagnosis;
// allowed_paths was in fact correct. `status=error` alone says a tool refused without saying why,
// which is not a diagnosis, it is a prompt to guess.
//
// FAILURE ONLY, deliberately. A successful call's arguments are already durable in
// state.db tool_calls, and copying every payload onto every event would bury the failures in the
// trail that exists to make them findable.
//
// rec.Input has already been through agenttools.RedactToolInput at the caller, so credential
// shapes and operator literals are scrubbed before they reach this event -- a diagnostic must not
// become the place secrets leak.
func toolFinishedEventDetails(rec ToolExecutionRecord) map[string]any {
	details := map[string]any{
		"tool_call_id":       rec.ToolCallID,
		"tool_name":          rec.ToolName,
		"status":             rec.Status,
		"duration_ms":        rec.DurationMs,
		"tool_error_streak":  rec.ErrorStreak,
		"exploration_streak": rec.ExplorationStreak,
	}
	if rec.Status == "error" || rec.Status == "denied" || strings.HasPrefix(rec.Status, "denied_") {
		details["tool_input"] = rec.Input
		details["error"] = rec.Output
		if rec.Status != "error" {
			details["reason"] = rec.Output
		}
	}
	if rec.StreakGuardExemption != "" {
		details["streak_guard_exemption"] = rec.StreakGuardExemption
	}
	if len(rec.RecalledMemories) > 0 {
		details["recalled_memories"] = rec.RecalledMemories
	}
	return details
}

// streakGuardExemptionReason explains why the normal exploration_streak guard
// does not fire on a read-only call, so turn_diagnostic_events shows exemptions
// explicitly instead of silence (#261).
func streakGuardExemptionReason(session *Session, toolName string) string {
	if !agenttools.IsReadOnlyExploration(toolName) {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(toolName), agenttools.RequestToolsName) {
		return "request_tools"
	}
	if !isDirectExecutionTurn(session) {
		intent := ""
		if session != nil {
			intent = strings.TrimSpace(session.TaskIntent())
		}
		if intent == "" {
			return "non_direct_turn"
		}
		return "non_direct_turn:" + intent
	}
	if isReadOnlyInspectionRequest(session) {
		profile := ""
		if session != nil {
			profile = strings.TrimSpace(session.TurnToolProfile())
		}
		if profile != "" {
			return "exempt:" + profile
		}
		return "exempt:read_only_request"
	}
	return ""
}
