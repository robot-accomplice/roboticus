// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/llm"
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

type readOnlyGuardTrigger struct {
	fired   bool
	guard   string
	counter int
	limit   int
}

func (l *Loop) recordReadOnlyArgs(toolName, args string) {
	key := agenttools.ReplayFingerprintForCall(toolName, args).Key
	l.mu.Lock()
	if l.seenReadOnlyArgs == nil {
		l.seenReadOnlyArgs = make(map[string]map[string]bool)
	}
	if l.seenReadOnlyArgs[toolName] == nil {
		l.seenReadOnlyArgs[toolName] = make(map[string]bool)
	}
	l.seenReadOnlyArgs[toolName][key] = true
	l.mu.Unlock()
}

func (l *Loop) readOnlyExplorationTrigger(session *Session, tc llm.ToolCall) readOnlyGuardTrigger {
	if !agenttools.IsReadOnlyExploration(tc.Function.Name) {
		return readOnlyGuardTrigger{}
	}
	if recallsGatheredEvidence(session, tc) {
		l.mu.Lock()
		alreadyRecalled := l.hasRecalledEvidenceLocked(tc)
		l.mu.Unlock()
		if !alreadyRecalled {
			return readOnlyGuardTrigger{}
		}
	}
	argKey := agenttools.ReplayFingerprintForCall(tc.Function.Name, tc.Function.Arguments).Key
	l.mu.Lock()
	unchangedForTool := l.unchangedReadOnlyByTool[tc.Function.Name]
	seenForTool := l.seenReadOnlyArgs[tc.Function.Name]
	hasSeenArgs := len(seenForTool) > 0
	argAlreadySeen := seenForTool[argKey]
	explorationStreak := l.readOnlyExplorationStreak
	totalReadOnly := l.totalReadOnlyCalls
	l.mu.Unlock()
	if unchangedForTool >= unchangedReadOnlyHardLimit {
		// Hard ceiling on identical-hash results from one tool regardless of
		// arguments so varying patterns returning the same empty output cannot
		// loop forever (#261).
		return readOnlyGuardTrigger{
			fired:   true,
			guard:   "unchanged_result_hard_cap",
			counter: unchangedForTool,
			limit:   unchangedReadOnlyHardLimit,
		}
	}
	if unchangedForTool >= unchangedReadOnlyChurnLimit {
		// Allow a call with arguments never seen in this turn to run once so a
		// new query/pattern is not permanently blocked by an earlier pattern's
		// unchanged-result streak (#243).
		if !hasSeenArgs || argAlreadySeen {
			return readOnlyGuardTrigger{
				fired:   true,
				guard:   "unchanged_result",
				counter: unchangedForTool,
				limit:   unchangedReadOnlyChurnLimit,
			}
		}
	}
	// Hard per-turn cap across EVERY tool profile and intent (inspection and
	// memory-action turns included) so a model cannot burn unlimited read-only
	// calls until timeout (#261).
	if hardLimit := l.effectiveReadOnlyHardCap(); hardLimit > 0 {
		if totalReadOnly >= hardLimit {
			return readOnlyGuardTrigger{
				fired:   true,
				guard:   "read_only_hard_cap",
				counter: totalReadOnly,
				limit:   hardLimit,
			}
		}
	}
	if !isDirectExecutionTurn(session) || isReadOnlyInspectionRequest(session) {
		return readOnlyGuardTrigger{}
	}
	// Do not suppress request_tools (the escape hatch to load the action tool) or
	// the first call to a tool hydrated via request_tools in this turn; subsequent
	// calls count toward the streak normally (#259).
	if strings.EqualFold(strings.TrimSpace(tc.Function.Name), agenttools.RequestToolsName) ||
		l.isFirstCallToHydratedTool(tc.Function.Name) {
		return readOnlyGuardTrigger{}
	}
	threshold := l.config.MaxReadOnlyExploration
	if threshold <= 0 {
		return readOnlyGuardTrigger{}
	}
	if explorationStreak >= threshold {
		return readOnlyGuardTrigger{
			fired:   true,
			guard:   "exploration_streak",
			counter: explorationStreak,
			limit:   threshold,
		}
	}
	return readOnlyGuardTrigger{}
}

// effectiveReadOnlyHardCap resolves the per-turn total read-only tool call ceiling:
// negative disables the cap, positive pins it explicitly, and 0 derives
// DefaultReadOnlyHardCapMultiplier * MaxReadOnlyExploration when exploration capping is active.
func (l *Loop) effectiveReadOnlyHardCap() int {
	if l.config.ReadOnlyHardCap < 0 {
		return 0
	}
	if l.config.ReadOnlyHardCap > 0 {
		return l.config.ReadOnlyHardCap
	}
	if l.config.MaxReadOnlyExploration > 0 {
		return core.DefaultReadOnlyHardCapMultiplier * l.config.MaxReadOnlyExploration
	}
	return 0
}

func (l *Loop) noteToolOutcome(session *Session, tc llm.ToolCall, toolName string, result *agenttools.Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ranTools == nil {
		l.ranTools = make(map[string]bool)
	}
	l.ranTools[strings.ToLower(strings.TrimSpace(toolName))] = true
	switch {
	case l.isFirstGatheredEvidenceRecall(session, tc):
		// Reading back a withheld tool result once is neither exploration nor execution
		// progress, so the streak stays where it was. Repeated recalls of the same
		// tool_call_id fall through and count as read-only exploration.
	case strings.EqualFold(strings.TrimSpace(toolName), "echo"):
		// echo is a diagnostic no-op, never execution progress (#257).
	case result != nil && result.Outcome == agenttools.OutcomeFailed:
		// A failed call is never execution progress; failed read-only calls still count
		// toward exploration bounds so alternating failing read-only tools cannot loop forever.
		if agenttools.IsReadOnlyExploration(toolName) {
			l.readOnlyExplorationStreak++
			l.totalReadOnlyCalls++
		}
	case agenttools.MakesExecutionProgress(toolName):
		l.readOnlyExplorationStreak = 0
	case inspectionEvidenceCountsAsProgress(session, toolName, result):
		l.readOnlyExplorationStreak = 0
		if agenttools.IsReadOnlyExploration(toolName) {
			l.totalReadOnlyCalls++
		}
	case agenttools.IsReadOnlyExploration(toolName):
		l.readOnlyExplorationStreak++
		l.totalReadOnlyCalls++
	default:
		l.readOnlyExplorationStreak = 0
	}
}

// hasRecalledEvidenceLocked reports whether tc's tool_call_id was already recalled in this turn.
// Caller holds l.mu.
func (l *Loop) hasRecalledEvidenceLocked(tc llm.ToolCall) bool {
	var args struct {
		ToolCallID string `json:"tool_call_id"`
	}
	if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil {
		return false
	}
	id := strings.TrimSpace(args.ToolCallID)
	return id != "" && l.recalledEvidenceIDs[id]
}

// isFirstGatheredEvidenceRecall returns true only on the first recall_memory call for a given
// withheld tool_call_id in this turn. Caller holds l.mu.
func (l *Loop) isFirstGatheredEvidenceRecall(session *Session, tc llm.ToolCall) bool {
	if !recallsGatheredEvidence(session, tc) {
		return false
	}
	var args struct {
		ToolCallID string `json:"tool_call_id"`
	}
	if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil {
		return false
	}
	id := strings.TrimSpace(args.ToolCallID)
	if id == "" {
		return false
	}
	if l.recalledEvidenceIDs == nil {
		l.recalledEvidenceIDs = make(map[string]bool)
	}
	if l.recalledEvidenceIDs[id] {
		return false
	}
	l.recalledEvidenceIDs[id] = true
	return true
}

// recallsGatheredEvidence reports whether tc is a recall_memory call that names, by tool_call_id, a
// tool result this session already holds. The request builder withholds large or older results to fit
// the window and tells the model to fetch them this way (context_newest_evidence.go,
// context_request_assembly.go). That fetch reads back evidence the turn gathered; counting it as
// exploration made the churn guard end the turn on the step the framework asked for (loyd turn
// 52cb55a5). A recall by query or memory_id still explores and still counts.
// recallMemoryToolName is the tool the request builder names when it withholds a result.
const recallMemoryToolName = "recall_memory"

func recallsGatheredEvidence(session *Session, tc llm.ToolCall) bool {
	if session == nil || tc.Function.Name != recallMemoryToolName {
		return false
	}
	var args struct {
		ToolCallID string `json:"tool_call_id"`
	}
	if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil {
		return false
	}
	id := strings.TrimSpace(args.ToolCallID)
	if id == "" || id == tc.ID {
		return false
	}
	for _, m := range session.Messages() {
		if m.Role == "tool" && m.ToolCallID == id {
			return true
		}
	}
	return false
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
	l.unchangedReadOnlyStreak = 0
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

// isReadOnlyInspectionRequest reports whether the user's request is itself a read-only
// search, list, find, or inspection task where read-only tool calls ARE the requested
// action rather than procrastination before acting (#239).
func isReadOnlyInspectionRequest(session *Session) bool {
	if session == nil {
		return false
	}
	switch strings.TrimSpace(session.TurnToolProfile()) {
	case "focused_inspection", "focused_source_code":
		return true
	}
	var userText string
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" && strings.TrimSpace(msgs[i].Content) != "" {
			userText = strings.ToLower(msgs[i].Content)
			break
		}
	}
	if userText == "" {
		return false
	}
	mutatingCues := []string{
		"write", "create", "edit", "modify", "update", "delete", "remove",
		"fix", "refactor", "implement", "build", "send", "schedule", "deploy",
		"replace", "patch", "add a", "add an",
	}
	for _, cue := range mutatingCues {
		if hasWordCue(userText, cue) {
			return false
		}
	}
	readOnlyCues := []string{
		"search", "find", "list", "inspect", "scan", "grep", "locate",
		"show me", "check", "look up", "look for",
	}
	for _, cue := range readOnlyCues {
		if hasWordCue(userText, cue) {
			return true
		}
	}
	return false
}

// hasWordCue reports whether lower contains phrase bounded by non-letter/digit characters
// (or string edges), preventing false positives like "checklist" matching "list" and false
// negatives like "delete." missing "delete ".
func hasWordCue(lower, phrase string) bool {
	isWord := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
	}
	start := 0
	for {
		idx := strings.Index(lower[start:], phrase)
		if idx < 0 {
			return false
		}
		abs := start + idx
		leftOK := abs == 0 || !isWord(lower[abs-1])
		end := abs + len(phrase)
		rightOK := end == len(lower) || !isWord(lower[end])
		if leftOK && rightOK {
			return true
		}
		start = abs + 1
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
