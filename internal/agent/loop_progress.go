// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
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

func routeForInferenceOutcome(requestModel, provider, responseModel string) string {
	model := strings.TrimSpace(responseModel)
	if model == "" {
		model = strings.TrimSpace(requestModel)
	}
	provider = strings.TrimSpace(provider)
	switch {
	case provider != "" && model != "":
		return provider + "/" + model
	case model != "":
		return model
	default:
		return "unknown"
	}
}

func toolResultCount(session *Session) int {
	if session == nil {
		return 0
	}
	count := 0
	for _, msg := range session.Messages() {
		if msg.Role == "tool" {
			count++
		}
	}
	return count
}

func responseSkeleton(content string, placeholderOnly bool) string {
	if placeholderOnly {
		return "placeholder"
	}
	trimmed := strings.ToLower(strings.TrimSpace(content))
	if trimmed == "" {
		return "empty"
	}
	var b strings.Builder
	lastSpace := false
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastSpace = false
		case r == ' ' || r == '\n' || r == '\t' || r == '\r':
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
		if b.Len() >= 160 {
			break
		}
	}
	skeleton := strings.TrimSpace(b.String())
	if skeleton == "" {
		return "empty"
	}
	return skeleton
}

func (l *Loop) detectSameRouteNoProgress(ctx context.Context, route string, resp *llm.Response, placeholderOnly bool, toolResultsSeen int) bool {
	threshold := l.config.MaxSameRouteNoProgress
	if threshold <= 0 {
		return false
	}
	if resp == nil || len(resp.ToolCalls) > 0 {
		l.mu.Lock()
		priorStreak := l.lastNoProgress.streak
		l.lastNoProgress = recentInferenceOutcome{}
		l.mu.Unlock()
		// A building no-progress streak broke because this turn called a tool: real
		// progress. Record the escape so a soak can measure the recovery rate.
		l.recordSameRouteStreakRecovered(ctx, route, priorStreak, "tool_call")
		return false
	}
	current := recentInferenceOutcome{
		route:           route,
		skeleton:        responseSkeleton(resp.Content, placeholderOnly),
		placeholderOnly: placeholderOnly,
		toolResultsSeen: toolResultsSeen,
		streak:          1,
	}
	l.mu.Lock()
	matched := l.lastNoProgress.route == current.route &&
		l.lastNoProgress.skeleton == current.skeleton &&
		l.lastNoProgress.toolResultsSeen == current.toolResultsSeen
	priorStreak := l.lastNoProgress.streak
	if matched {
		current.streak = l.lastNoProgress.streak + 1
	}
	l.lastNoProgress = current
	l.mu.Unlock()
	if !matched {
		// The streak reset: this turn produced a DIFFERENT response skeleton instead of
		// repeating, so the detector treats it as progress. Record so a soak measures how
		// often the pre-termination same-route sample actually escapes (recovery rate),
		// which decides whether MaxSameRouteNoProgress should drop to 1 on a slow local route.
		l.recordSameRouteStreakRecovered(ctx, route, priorStreak, "different_skeleton")
	}
	return current.streak >= threshold
}

// recordSameRouteStreakRecovered emits the Rule-14 streak-recovery counter: when a
// same-route no-progress streak that was BUILDING (priorStreak >= 1) breaks instead of
// terminating, it records the escape and the streak length it reached. Paired with the
// loop_terminated same_route_no_progress event (the non-recovery), a soak can compute the
// recovery rate at the pre-termination point (priorStreak == threshold-1) and decide on
// DATA whether the extra same-route sample earns its wall-clock on a slow local route,
// rather than dropping the threshold to 1 on the plausibility that a weak model never
// escapes. No-op when no streak was building or no observer is attached (unit tests).
func (l *Loop) recordSameRouteStreakRecovered(ctx context.Context, route string, priorStreak int, breakReason string) {
	if priorStreak < 1 {
		return
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	obs.RecordEvent("same_route_streak_recovered", "info",
		"same-route no-progress streak broke before termination",
		"A same-route no-progress streak was building, but the next sample changed shape or called a tool, so the streak reset instead of terminating. Recorded to measure the recovery rate that decides whether the pre-termination same-route retry earns its cost on a slow local route.",
		map[string]any{
			"route":        route,
			"prior_streak": priorStreak,
			"break_reason": breakReason,
			"threshold":    max(1, l.config.MaxSameRouteNoProgress),
		})
}

func (l *Loop) shouldTerminateReadOnlyExploration(session *Session, toolName string) bool {
	if !isDirectExecutionTurn(session) {
		return false
	}
	if !agenttools.IsReadOnlyExploration(toolName) {
		return false
	}
	threshold := l.config.MaxReadOnlyExploration
	if threshold <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readOnlyExplorationStreak >= threshold
}

func (l *Loop) noteToolOutcome(session *Session, toolName string, result *agenttools.Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case agenttools.MakesExecutionProgress(toolName):
		l.readOnlyExplorationStreak = 0
	case inspectionEvidenceCountsAsProgress(session, toolName, result):
		l.readOnlyExplorationStreak = 0
	case agenttools.IsReadOnlyExploration(toolName):
		l.readOnlyExplorationStreak++
	default:
		l.readOnlyExplorationStreak = 0
	}
}

func inspectionEvidenceCountsAsProgress(session *Session, toolName string, result *agenttools.Result) bool {
	if session == nil || result == nil {
		return false
	}
	if !turnProfileCountsReadOnlyEvidenceAsProgress(session.TurnToolProfile()) &&
		len(session.InspectionTargetRoots()) == 0 &&
		strings.TrimSpace(session.InspectionTargetSummary()) == "" {
		return false
	}
	switch agenttools.OperationClassForName(toolName) {
	case agenttools.OperationWorkspaceInspect:
		if proof, ok := agenttools.ParseInspectionProof(result.Metadata); ok {
			return proof.Count > 0 && !proof.Empty
		}
	case agenttools.OperationArtifactRead:
		if proof, ok := agenttools.ParseArtifactReadProof(result.Metadata); ok {
			return proof.Bytes > 0 ||
				strings.TrimSpace(proof.Content) != "" ||
				strings.TrimSpace(proof.ContentPreview) != ""
		}
	}
	return false
}

func turnProfileCountsReadOnlyEvidenceAsProgress(profile string) bool {
	switch strings.TrimSpace(profile) {
	case "focused_inspection", "focused_analysis_authoring", "focused_source_code":
		return true
	default:
		return false
	}
}

func (l *Loop) resetReadOnlyExploration() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readOnlyExplorationStreak = 0
}

func (l *Loop) currentReadOnlyExplorationStreak() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readOnlyExplorationStreak
}

func isDirectExecutionTurn(session *Session) bool {
	if session == nil {
		return false
	}
	if strings.TrimSpace(session.TaskPlannedAction()) != "execute_directly" {
		return false
	}
	switch strings.TrimSpace(session.TaskIntent()) {
	case "task", "code":
		return true
	default:
		return false
	}
}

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
	// A read_page result is ~85% element records whose refs die at the next navigation. Reclaim the
	// dead ones the moment a newer read supersedes them, or a dozen reads blow the model's context
	// carrying vocabulary the agent is forbidden to use (the functional-gate gate died exactly there).
	if toolName == readPageToolName && !isError {
		// COMPACT-1: dead element refs are ALWAYS reclaimed (per-page, unusable after a newer read),
		// but the superseded page TEXT is only dropped when the model's context window is small enough
		// that accumulation risks overflow (the 32k-local-context failure this compaction was built
		// for). On a large-context model, keep the text so a multi-page comparison task does not lose
		// prior pages' content for a budget problem it does not have. 0 (unknown window) stays
		// conservative and drops the text.
		windowTokens := l.modelContextWindow()
		keepText := windowTokens >= largeContextWindowKeepsSupersededText
		if n := compactSupersededReadPages(session, keepText); n > 0 {
			// Dropping page text the agent read is a mid-turn context mutation an RCA must be able to
			// see ("why did the multi-page comparison lose page 1?"), not a silent SetMessages.
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("superseded_read_pages_compacted", "info",
					"older browser_read_page results compacted",
					"A newer browser_read_page superseded earlier reads; the framework reclaimed their dead element refs, and (on a small context window) their page text, to avoid a context overflow that would end the workflow. The live read is untouched.",
					map[string]any{
						"compacted_reads":      n,
						"page_text_dropped":    !keepText,
						"model_context_window": windowTokens,
					})
			}
		}
	}
	l.recordToolExecution(ctx, ToolExecutionRecord{
		TurnID:     core.TurnIDFromCtx(ctx),
		ToolCallID: tc.ID,
		ToolName:   toolName,
		Input:      input,
		Output:     output,
		Status:     status,
		DurationMs: durationMs,
	})
}

// boundToolResultForContext applies the per-result context budget to any tool's output, parking the
// overflow so it stays retrievable. Returns what the model should see.
//
// An ERROR result is never bounded: error text is short by nature, and it is the one output whose
// tail (the actual cause) matters more than its head. Trimming a failure to make room would hide
// the reason the turn is in trouble.
func (l *Loop) boundToolResultForContext(ctx context.Context, session *Session, toolName, output string, isError bool) string {
	if isError || l.config.ToolResultContextBytes < 0 {
		return output
	}
	bounded, overflow := BoundToolResult(output, l.config.ToolResultContextBytes)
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
				"tool": toolName, "total_bytes": len(output), "kept_bytes": len(bounded),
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
		"tool_call_id": rec.ToolCallID,
		"tool_name":    rec.ToolName,
		"status":       rec.Status,
		"duration_ms":  rec.DurationMs,
	}
	if rec.Status == "error" {
		details["tool_input"] = rec.Input
		details["error"] = rec.Output
	}
	return details
}
