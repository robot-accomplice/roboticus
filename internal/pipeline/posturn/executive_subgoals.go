// Code organization: part of package posturn, split by responsibility (~500-line cap).
//
// ExecutiveContext carries the narrow turn-plan inputs for post-turn executive-state
// growth, and turnIncompleteSignal derives whether the current turn suffered a
// structural execution failure (tool error or blocked off-surface tool) rather than
// guessing from prose phrase lists (KOP-420).

package posturn

import "roboticus/internal/session"

// ExecutiveContext is the narrow replacement for VerificationContext: exactly the two fields
// the post-turn writers read, and nothing a model has to be asked for.
type ExecutiveContext struct {
	Subgoals      []string
	EvidenceItems []string
}

// turnIncompleteSignal inspects the current turn's recorded structural signals
// (since the latest user message) and returns a non-empty reason when execution
// was incomplete (e.g. a tool call failed or an off-surface tool was blocked).
// Returns "" when the turn completed structurally without tool failures.
func turnIncompleteSignal(s *session.Session) string {
	if s == nil {
		return ""
	}
	msgs := s.Messages()
	lastUser := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUser = i
			break
		}
	}
	start := 0
	if lastUser >= 0 {
		start = lastUser + 1
	}
	for i := start; i < len(msgs); i++ {
		if msgs[i].Role == "tool" && msgs[i].ToolFailed {
			return "tool_error"
		}
	}
	if len(s.OffSurfaceRealToolBlockedTools()) > 0 {
		return "off_surface_tool_blocked"
	}
	return ""
}
