package agent

import (
	"fmt"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
)

// When the budget forces a current-turn step out of the request whole, the elision note alone says
// only that "some earlier tool results" were removed. For a read that is enough: the model can recall
// it. For a step that changed something outside the turn it is not: on 2026-12-05 (turn bb9dd355) a
// sent email vanished from the request this way and the model sent a second one. So each dropped
// step that is not a read-only exploration stays named, with the first line of its result.
const (
	// maxListedElidedSteps bounds the list so a long tool-heavy turn cannot grow the request
	// without limit (the cron-growth property). The newest steps are listed first.
	maxListedElidedSteps = 8
	// maxElidedStepLineChars bounds one listed step.
	maxElidedStepLineChars = 160
)

// elidedStepsHeader introduces the list inside the elision note.
const elidedStepsHeader = "These steps of this turn are DONE and changed something outside it. Their records were removed to fit the window. Do not repeat them:"

// elidedSideEffectSteps returns one line for each tool call in msgs that is not a read-only
// exploration: the tool name, FAILED when it failed, and the first line of its result.
func elidedSideEffectSteps(msgs []llm.Message) []string {
	results := map[string]llm.Message{}
	for _, m := range msgs {
		if m.Role == "tool" {
			results[m.ToolCallID] = m
		}
	}
	var lines []string
	for _, m := range msgs {
		for _, tc := range m.ToolCalls {
			name := tc.Function.Name
			if agenttools.IsReadOnlyExploration(name) {
				continue
			}
			line := "- " + name
			if res, ok := results[tc.ID]; ok {
				if res.ToolFailed {
					line += " FAILED"
				}
				if first := resultFirstLine(res.Content); first != "" {
					line += ": " + first
				}
			}
			if len(line) > maxElidedStepLineChars {
				line = textutil.TruncateBytes(line, maxElidedStepLineChars) + "..."
			}
			lines = append(lines, line)
		}
	}
	return lines
}

// elisionNote is the note that replaces dropped current-turn steps. steps are listed newest first
// and already bounded; omitted counts the side-effect steps past the bound.
func elisionNote(steps []string, omitted int) string {
	if len(steps) == 0 {
		return currentTurnEvidenceElision
	}
	var b strings.Builder
	b.WriteString(currentTurnEvidenceElision)
	b.WriteString("\n" + elidedStepsHeader)
	for _, s := range steps {
		b.WriteString("\n" + s)
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "\n- and %d earlier such steps", omitted)
	}
	return b.String()
}

// elisionNoteReserve is the most the note can cost for this turn, reserved before selection so the
// note never pushes the request over its budget. Only the side-effect steps the turn actually has are
// counted: a turn without one reserves what the plain note costs, as before.
func (cb *ContextBuilder) elisionNoteReserve(chunks []conversationChunk, latestUserChunkIdx int) int {
	var steps []string
	for i := len(chunks) - 1; i > latestUserChunkIdx && latestUserChunkIdx >= 0; i-- {
		steps = append(steps, elidedSideEffectSteps(chunks[i].Messages)...)
	}
	omitted := 0
	if len(steps) > maxListedElidedSteps {
		omitted = len(steps) - maxListedElidedSteps
		steps = steps[:maxListedElidedSteps]
	}
	return cb.estimateTokens(elisionNote(steps, omitted))
}

// resultFirstLine returns the first line of a tool result: for a step that changed something
// outside the turn, the line that says what it did ("Sent to ...").
func resultFirstLine(content string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(content), "\n")
	return first
}

// sideEffectStubSuffix returns what a stubbed result of a side-effecting tool keeps of its output:
// the first line, bounded like an elided step. A stub of such a step that says only "completed"
// leaves the model unable to tell what was sent or changed, which is the repeat-send failure the
// elision list exists for. Read-only explorations keep nothing: the model can recall them.
func sideEffectStubSuffix(m llm.Message) string {
	if agenttools.IsReadOnlyExploration(m.Name) {
		return ""
	}
	first := resultFirstLine(m.Content)
	if first == "" {
		return ""
	}
	if len(first) > maxElidedStepLineChars {
		first = textutil.TruncateBytes(first, maxElidedStepLineChars) + "..."
	}
	return " It reported: " + first
}
