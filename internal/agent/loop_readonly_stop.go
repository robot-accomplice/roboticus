// Code organization: part of package agent. The read-only exploration guard's stop, split from loop_turnsurface.go (~500-line cap).
package agent

import (
	"context"
	"fmt"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
)

// isToolDiscoveryCall reports whether toolName is a lightweight tool-discovery
// call. Discovery calls are excluded from the short read-only exploration streak
// so finding the right tool does not starve the subsequent diagnostic call, while
// still remaining bounded by read_only_hard_cap and unchanged_result.
func isToolDiscoveryCall(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case agenttools.RequestToolsName, "get_tool_list", "search_capabilities", "list-available-skills":
		return true
	default:
		return false
	}
}

// requestToolsHydratesActionTool reports whether a request_tools call asks to
// load at least one non-read-only tool. Exempting such hydration calls from
// read_only_hard_cap lets the model load the action tool it needs (for example
// bash or write_file) after read-only exploration, while keeping pure read-only
// churn bounded by unchanged_result and MaxTurns.
func requestToolsHydratesActionTool(toolName, rawArgs string) bool {
	if !strings.EqualFold(strings.TrimSpace(toolName), agenttools.RequestToolsName) {
		return false
	}
	for _, name := range agenttools.RequestedToolNames(rawArgs) {
		if strings.TrimSpace(name) == "" {
			continue
		}
		if !agenttools.IsReadOnlyExploration(name) {
			return true
		}
	}
	return false
}

// readOnlyStopMessage formats the tool result returned when a read-only churn
// guard stops a call. It speaks to the MODEL, never to the user, and uses the
// firing guard's own counter rather than always reporting the streak counter
// (which can be 0 when unchanged_result or read_only_hard_cap fires, #295).
func readOnlyStopMessage(guardName, toolName string, counter, streak int) string {
	n := counter
	if n <= 0 {
		n = streak
	}
	switch guardName {
	case "unchanged_result", "unchanged_result_hard_cap":
		return fmt.Sprintf(
			"Not run. Tool %s returned the same result %d times in a row. "+
				"Stop repeating it: use what you already have to do what the user asked, or tell the user plainly what you still need and why.",
			toolName, n,
		)
	case "read_only_hard_cap":
		return fmt.Sprintf(
			"Not run. This turn has already made %d read-only calls without completing the request. "+
				"Stop gathering: use what you already have to do what the user asked, or tell the user plainly what you still need and why.",
			n,
		)
	default:
		return fmt.Sprintf(
			"Not run. This turn has made %d read-only calls in a row without acting on the request. "+
				"Stop gathering: use what you already have to do what the user asked, or tell the user plainly what you still need and why.",
			n,
		)
	}
}

// stopReadOnlyExploration handles a read-only call past the exploration threshold on a direct
// execution turn. The calls in blocked (this one and the rest of its batch) are answered "not run".
//
// The guard used to end the turn and write its own reply: "I stopped because this direct execution
// turn kept gathering context without taking action...". That text reached Telegram as the agent's
// answer to "Redraft it and send it ASAP" (turn 5b014470, 2026-12-05). Framework text must never
// stand in for the model's reply, so the guard now escalates and lets the model answer:
//
//  1. First stop: the calls are not run and tools stay live, so the model can still act.
//  2. Second stop: reflect, where tools are off and the model must write the reply.
//  3. Third stop (reflect asked for more exploration): the turn ends. finalizeContent ships the
//     model's own reflect text; nothing is added here.
func (l *Loop) stopReadOnlyExploration(ctx context.Context, session *Session, blocked []llm.ToolCall, trigger readOnlyGuardTrigger) Action {
	tc := blocked[0]
	streak := l.currentReadOnlyExplorationStreak()
	l.mu.Lock()
	l.readOnlyExplorationStops++
	stop := l.readOnlyExplorationStops
	l.mu.Unlock()

	guardName := trigger.guard
	if guardName == "" {
		guardName = "exploration_streak"
	}
	counter := trigger.counter
	limit := trigger.limit
	if limit <= 0 {
		limit = max(1, l.config.MaxReadOnlyExploration)
	}

	details := map[string]any{
		"reason_code":         "exploratory_tool_churn",
		"guard":               guardName,
		"counter":             counter,
		"limit":               limit,
		"stop":                stop,
		"blocked_calls":       len(blocked),
		"tool_name":           tc.Function.Name,
		"tool_call_id":        tc.ID,
		"tool_arguments":      llBoundedSnippet(agenttools.RedactToolInput(tc.Function.Arguments), 800),
		"operation_class":     string(agenttools.OperationClassForName(tc.Function.Name)),
		"exploration_streak":  streak,
		"repeat_threshold":    max(1, l.config.MaxReadOnlyExploration),
		"task_intent":         session.TaskIntent(),
		"task_planned_action": session.TaskPlannedAction(),
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs != nil {
		obs.SetSummaryField("primary_diagnosis", "exploratory_tool_churn")
	}
	if stop >= 3 {
		if obs != nil {
			obs.RecordEvent("loop_terminated", "error",
				"terminated exploratory read-only tool churn",
				"The model kept making read-only calls after it was told to stop and after a tools-off reflection, so the framework ended the turn. The reply is the model's own reflection text.",
				details)
		}
		l.terminate("loop terminated: exploratory read-only tool churn")
		return ActionFinish
	}

	output := readOnlyStopMessage(guardName, tc.Function.Name, counter, streak)
	for _, call := range blocked {
		l.addToolResultAndRecord(ctx, session, call, call.Function.Name, call.Function.Arguments, output, ledgervocab.ToolCallStatusSuppressed, true, 0)
	}
	next, summary := ActionObserve, "stopped read-only exploration; the model continues with tools live"
	if stop == 2 {
		next, summary = ActionReflect, "stopped read-only exploration again; the model answers in reflection with tools off"
	}
	if obs != nil {
		obs.RecordEvent("read_only_exploration_stopped", "warn", summary,
			"A direct execution turn kept making read-only calls without acting. The framework did not run the calls and told the model to act or answer; the model, not the framework, writes the reply.",
			details)
	}
	return next
}
