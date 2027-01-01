// Code organization: part of package pipeline, split from post_turn.go (~500-line cap).
package posturn

import (
	"strings"
	"unicode"
	"unicode/utf8"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/session"
	"roboticus/internal/textutil"
)

// ChunkText splits text into chunks at sentence boundaries, each up to maxChars.
// Exported for testing.
func ChunkText(text string, maxChars int) []string {
	if maxChars <= 0 {
		maxChars = 512
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if len(text) <= maxChars {
		return []string{text}
	}

	var chunks []string
	remaining := text

	for len(remaining) > 0 {
		if len(remaining) <= maxChars {
			chunks = append(chunks, strings.TrimSpace(remaining))
			break
		}

		// Find the best sentence boundary within the budget.
		cutPoint := findSentenceBoundary(remaining, maxChars)
		chunk := strings.TrimSpace(remaining[:cutPoint])
		if chunk != "" {
			chunks = append(chunks, chunk)
		}
		remaining = strings.TrimSpace(remaining[cutPoint:])
	}

	return chunks
}

// findSentenceBoundary finds the best split point at a sentence boundary
// within maxChars. Falls back to word boundary, then hard cut.
func findSentenceBoundary(text string, maxChars int) int {
	if maxChars >= len(text) {
		return len(text)
	}

	// Look for sentence terminators (. ! ?) followed by space or end.
	bestSentence := -1
	for i := maxChars - 1; i > maxChars/3; i-- {
		if i >= len(text) {
			continue
		}
		r := rune(text[i])
		if (r == '.' || r == '!' || r == '?') && (i+1 >= len(text) || unicode.IsSpace(rune(text[i+1]))) {
			bestSentence = i + 1
			break
		}
	}
	if bestSentence > 0 {
		return bestSentence
	}

	// Fall back to word boundary.
	for i := maxChars; i > maxChars/2; i-- {
		if i < len(text) && unicode.IsSpace(rune(text[i])) {
			return i
		}
	}

	// Hard cut as last resort, on a rune boundary. A budget smaller than the first rune would cut
	// nothing and ChunkText would loop forever: take that one rune whole instead.
	if cut := len(textutil.TruncateBytes(text, maxChars)); cut > 0 {
		return cut
	}
	_, size := utf8.DecodeRuneInString(text)
	return size
}

// extractErrorModesFromSession pulls error summaries from tool-result messages
// for any step in the promoted chain. Only the first error line is kept per
// step so the error_modes list stays scannable. Duplicates across the chain
// collapse via a seen-map.
func extractErrorModesFromSession(session *session.Session, steps []string) []string {
	if session == nil || len(steps) == 0 {
		return nil
	}
	stepSet := make(map[string]struct{}, len(steps))
	for _, step := range steps {
		stepSet[step] = struct{}{}
	}

	seen := make(map[string]struct{})
	var out []string
	msgs := session.Messages()
	for i, msg := range msgs {
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}
		for _, tc := range msg.ToolCalls {
			if _, ok := stepSet[tc.Function.Name]; !ok {
				continue
			}
			// An outside tool's error line is text its server wrote (KOP-311). A workflow is
			// recalled into later sessions, so that line stays out; the step name stays in.
			if agenttools.TaintsTurn(tc.Function.Name) {
				continue
			}
			if i+1 >= len(msgs) || msgs[i+1].Role != "tool" {
				continue
			}
			lower := strings.ToLower(msgs[i+1].Content)
			if !strings.HasPrefix(lower, "error") && !strings.HasPrefix(lower, "failed") && !strings.HasPrefix(lower, `{"error`) {
				continue
			}
			firstLine := strings.TrimSpace(msgs[i+1].Content)
			if newline := strings.Index(firstLine, "\n"); newline >= 0 {
				firstLine = firstLine[:newline]
			}
			if len(firstLine) > 160 {
				firstLine = textutil.TruncateBytes(firstLine, 160)
			}
			entry := tc.Function.Name + ": " + firstLine
			key := strings.ToLower(entry)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, entry)
			if len(out) >= 4 {
				return out
			}
		}
	}
	return out
}

// extractPreconditionsFromSession derives a small set of preconditions from
// the session's task state and user prompt intent signals. The goal is to
// capture what was true at the time the workflow succeeded so later callers
// can judge whether it applies to their situation.
func extractPreconditionsFromSession(session *session.Session) []string {
	if session == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	add := func(s string) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	if intent := session.TaskIntent(); intent != "" {
		add("intent = " + intent)
	}
	if complexity := session.TaskComplexity(); complexity != "" {
		add("complexity = " + complexity)
	}
	for _, goal := range session.TaskSubgoals() {
		if len(out) >= 4 {
			break
		}
		if len(goal) > 120 {
			goal = textutil.TruncateBytes(goal, 120)
		}
		add("subgoal: " + goal)
	}
	return out
}
