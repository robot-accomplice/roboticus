package agent

import (
	"fmt"
	"strings"

	"kopos/internal/agent/policy"
)

// approvalRefusal records one gated tool call that the approval gate refused in this turn: the
// operator denied it, or the request timed out. It is the gate's own decision, recorded where the
// gate makes it, so the reply can state the refusal without reading tool output text.
type approvalRefusal struct {
	toolName string
	decision policy.ApprovalStatus
}

// rememberApprovalRefusal records a gate refusal for this turn. The Loop is constructed per RunLoop
// call, so this is per-turn state.
func (l *Loop) rememberApprovalRefusal(toolName string, decision policy.ApprovalStatus) {
	l.mu.Lock()
	l.approvalRefusals = append(l.approvalRefusals, approvalRefusal{toolName: toolName, decision: decision})
	l.mu.Unlock()
}

// approvalRefusalsThisTurn returns a copy of this turn's recorded gate refusals.
func (l *Loop) approvalRefusalsThisTurn() []approvalRefusal {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]approvalRefusal(nil), l.approvalRefusals...)
}

// describeApprovalRefusals builds the operator-facing reply from the recorded gate decisions only.
// Turn c10f45f6 (2026-11-19) hid a 900 s send_email timeout behind the generic evidence notice; the
// operator could not tell that one approval was all the turn needed.
func describeApprovalRefusals(refusals []approvalRefusal) string {
	lines := make([]string, 0, len(refusals))
	for _, r := range refusals {
		lines = append(lines, describeApprovalRefusal(r))
	}
	return strings.Join(lines, "\n")
}

func describeApprovalRefusal(r approvalRefusal) string {
	if r.decision == policy.ApprovalTimedOut {
		return fmt.Sprintf("I did not run %s: the approval request timed out. Approve it in Kopos, or ask me to try again.", r.toolName)
	}
	return fmt.Sprintf("I did not run %s: you denied the approval request.", r.toolName)
}
