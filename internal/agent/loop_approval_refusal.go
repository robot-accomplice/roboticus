package agent

import (
	"fmt"
	"strings"

	"roboticus/internal/agent/policy"
)

// turnRefusal records one tool call that the framework refused in this turn and the sentence that
// states it to the reader. It is built where the decision is made (the approval gate or the policy
// engine), so the reply states the refusal without reading tool output text.
type turnRefusal struct {
	statement string
	// endsToolPath is true when no retry in this turn can succeed (a policy denial on who is
	// asking or what the tool is). The loop then stops instead of asking the model again.
	endsToolPath bool
}

// rememberApprovalRefusal records a gate refusal for this turn. The Loop is constructed per RunLoop
// call, so this is per-turn state.
func (l *Loop) rememberApprovalRefusal(toolName string, decision policy.ApprovalStatus) {
	l.rememberRefusal(turnRefusal{statement: describeApprovalRefusal(toolName, decision)})
}

// rememberPolicyStop records a policy denial that ends the tool path (see
// policy.DecisionResult.EndsToolPath). The statement uses the rule's own reason.
func (l *Loop) rememberPolicyStop(toolName string, d policy.DecisionResult) {
	l.rememberRefusal(turnRefusal{
		statement:    fmt.Sprintf("I did not run %s: %s.", toolName, strings.TrimSuffix(d.Reason, ".")),
		endsToolPath: true,
	})
}

func (l *Loop) rememberRefusal(r turnRefusal) {
	l.mu.Lock()
	l.refusals = append(l.refusals, r)
	l.mu.Unlock()
}

// refusalsThisTurn returns a copy of this turn's recorded refusals.
func (l *Loop) refusalsThisTurn() []turnRefusal {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]turnRefusal(nil), l.refusals...)
}

// policyStoppedThisTurn reports whether a recorded refusal ends the tool path.
func (l *Loop) policyStoppedThisTurn() bool {
	for _, r := range l.refusalsThisTurn() {
		if r.endsToolPath {
			return true
		}
	}
	return false
}

// describeRefusals builds the reader-facing reply from the recorded decisions only.
// Turn c10f45f6 (2026-11-19) hid a 900 s send_email timeout behind the generic evidence notice; the
// operator could not tell that one approval was all the turn needed.
func describeRefusals(refusals []turnRefusal) string {
	lines := make([]string, 0, len(refusals))
	for _, r := range refusals {
		lines = append(lines, r.statement)
	}
	return strings.Join(lines, "\n")
}

func describeApprovalRefusal(toolName string, decision policy.ApprovalStatus) string {
	// WHY THERE IS NO "approve it in Roboticus" ANY MORE. That sentence sent the reader to a separate
	// view to answer a question asked in their own chat, which is not allowed for a known operator
	// or principal (Jon, 2026-11-23). The question is now asked and answered in the same chat, so
	// the only fact left to state is that no answer arrived in time.
	if decision == policy.ApprovalTimedOut {
		return fmt.Sprintf("I did not run %s: no answer arrived before the approval timed out. Ask me again when you are ready.", toolName)
	}
	return fmt.Sprintf("I did not run %s: you denied the approval request.", toolName)
}

// refusalNote tells the model, on the call that writes the reply, which tool calls the framework
// refused in this turn and why, so its own reply states them. Shaping, not an edit of the reply:
// the reader learns of a refusal from the model's text (turn c10f45f6 hid an approval timeout
// behind a generic notice; turn 4dbd668a replaced the whole answer with the denial sentence).
func refusalNote(refusals []turnRefusal) string {
	if len(refusals) == 0 {
		return ""
	}
	return "REFUSED IN THIS TURN\nThe framework refused these tool calls. They did not run and cannot run in this turn:\n" +
		describeRefusals(refusals) +
		"\nSay in your reply which action was refused and why, then answer from the results you have."
}
