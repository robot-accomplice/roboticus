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
	// WHY THERE IS NO "approve it in Kopos" ANY MORE. That sentence sent the reader to a separate
	// view to answer a question asked in their own chat, which is not allowed for a known operator
	// or principal (Jon, 2026-11-23). The question is now asked and answered in the same chat, so
	// the only fact left to state is that no answer arrived in time.
	if r.decision == policy.ApprovalTimedOut {
		return fmt.Sprintf("I did not run %s: no answer arrived before the approval timed out. Ask me again when you are ready.", r.toolName)
	}
	return fmt.Sprintf("I did not run %s: you denied the approval request.", r.toolName)
}
