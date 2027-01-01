package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// unchangedToolResultNotice is appended to a tool result that repeats an earlier
// result of the same tool in this turn (KOP-399). The guards that key on the
// arguments cannot see this case, because the model changes the arguments.
const unchangedToolResultNotice = "[Notice: this result is the same as an earlier " +
	"call of this tool in this turn. Repeating the call will not change it. Use a " +
	"different tool, or answer with what you have.]"

// unchangedReadOnlyChurnLimit is the number of consecutive unchanged read-only
// exploration tool results before the loop blocks repeated-argument calls.
const unchangedReadOnlyChurnLimit = 3

// unchangedReadOnlyHardLimit is the ceiling on consecutive identical-hash
// results from the same read-only tool regardless of arguments (#261).
const unchangedReadOnlyHardLimit = 4

// noticeUnchangedResult returns output with the notice appended when the same
// tool already returned the same output in this turn, and records the event.
func (l *Loop) noticeUnchangedResult(ctx context.Context, toolName, output string) string {
	sum := sha256.Sum256([]byte(output))
	key := toolName + ":" + hex.EncodeToString(sum[:])
	l.mu.Lock()
	if l.seenToolResults == nil {
		l.seenToolResults = make(map[string]int)
	}
	if l.unchangedReadOnlyByTool == nil {
		l.unchangedReadOnlyByTool = make(map[string]int)
	}
	l.seenToolResults[key]++
	repeats := l.seenToolResults[key] - 1
	if repeats > 0 && agenttools.IsReadOnlyExploration(toolName) {
		l.unchangedReadOnlyStreak++
		l.unchangedReadOnlyByTool[toolName]++
	} else if repeats == 0 {
		l.unchangedReadOnlyStreak = 0
		delete(l.unchangedReadOnlyByTool, toolName)
	}
	l.mu.Unlock()
	if repeats == 0 {
		return output
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_result_unchanged", "warning",
			"tool returned the same result as an earlier call in this turn",
			"The framework told the model that a repeated call returned an unchanged result.",
			map[string]any{"tool_name": toolName, "result_sha256": key[len(toolName)+1:], "prior_matches": repeats})
	}
	return output + "\n\n" + unchangedToolResultNotice
}
