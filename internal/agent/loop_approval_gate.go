// Code organization: part of package agent, split from loop_dispatch.go by responsibility (the approval gate) to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
)

// enforceApprovalGate applies the operator's approval policy to one tool call. It
// returns true when the call must NOT execute.
//
// The gate is FAIL CLOSED when approvals.enabled is true: a gated tool waits for an
// operator decision, and an unknown, denied, cancelled or expired decision never runs
// the tool. See awaitApprovalDecision (synchronous) and yieldForApproval (async).
func (l *Loop) enforceApprovalGate(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.approvals == nil {
		return false
	}
	// Blocked tools are rejected outright. A gated tool waits for an operator decision
	// when approvals.enabled is true. It logs a warning and proceeds only when approval
	// enforcement is off, which the branch below states again at the point it happens.
	//
	// ClassifyCall, not ClassifyTool: an [[approvals.rules]] entry decides on the CALL's arguments,
	// so the same tool can pass for an internal recipient and ask for an external one. matchedRule
	// names the rule that decided, and rides into the diagnostics so an operator reading the event
	// trail can tell which of several rules acted.
	classification, matchedRule := l.approvals.ClassifyCall(execToolName, execArgs)
	switch classification {
	case policy.ToolBlocked:
		l.resetReadOnlyExploration()
		output, reasonCode, detail := policy.DescribeBlockedCall(execToolName, matchedRule)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_blocked_by_approval", "error",
				"tool call blocked by approval policy",
				detail,
				map[string]any{
					"tool_call_id": tc.ID,
					"tool_name":    execToolName,
					"reason_code":  reasonCode,
					"matched_rule": matchedRule,
				},
			)
		}
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, db.ToolCallStatusBlocked, true, 0)
		log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("tool call blocked by approval classification")
		return true
	case policy.ToolGated:
		if !l.approvals.Enabled() {
			// Approval enforcement is off: keep the audited warn-and-proceed behavior so a
			// gated_tools list without approvals.enabled never silently changes execution
			// semantics.
			if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
				obs.RecordEvent("tool_call_gated", "warning",
					"gated tool executed without explicit approval",
					"The framework executed a tool configured as gated. Approval enforcement is off (approvals.enabled=false), so gated tools proceed with a warning for the audit log.",
					map[string]any{
						"tool_call_id": tc.ID,
						"tool_name":    execToolName,
						"reason_code":  "tool_gated",
						"matched_rule": matchedRule,
					},
				)
			}
			log.Warn().Str("tool", execToolName).Str("session", session.ID).Msg("gated tool executed (approval enforcement off)")
			return false
		}
		// Enforce. Two models: synchronous block (the turn goroutine waits), or async
		// yield-resume (the turn suspends and a reconciler resumes it after approval).
		if l.tryOperatorChatAutoApprove(ctx, session, tc, execToolName, execArgs) {
			return false
		}
		if l.approvals.Async() {
			return l.yieldForApproval(ctx, session, tc, execToolName, execArgs)
		}
		return l.awaitApprovalDecision(ctx, session, tc, execToolName, execArgs)
	}
	return false
}

// yieldForApproval is the async (yield-resume) gate for a gated tool call. On each entry it
// reads the persisted decision: approved -> proceed to execution (idempotent, because a call
// with a committed tool-result message is no longer pending); denied/timed_out -> record a
// model-visible result and skip; pending/unknown -> open the request on first sight and
// SUSPEND the turn (set l.suspended), returning skip so act/Run unwind and Run returns
// ErrTurnSuspended. The turn goroutine is freed; a reconciler re-runs the turn after approval.
func (l *Loop) yieldForApproval(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	approvalID := resolveAsyncApprovalID(ctx, tc, session.ID, execToolName, execArgs)
	switch l.approvals.Status(approvalID) {
	case policy.ApprovalApproved:
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_approved", "ok",
				"gated tool call approved (resumed)",
				"The operator approved the gated tool call; the suspended turn resumed and will now run it.",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName})
		}
		return false // proceed to execution
	case policy.ApprovalDenied, policy.ApprovalTimedOut:
		l.resetReadOnlyExploration()
		output := fmt.Sprintf("Tool %s was not approved by the operator; it did not run. "+
			"Ask the operator to approve it, or choose a different action.", execToolName)
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, string(l.approvals.Status(approvalID)), true, 0)
		l.rememberApprovalRefusal(execToolName, l.approvals.Status(approvalID))
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_denied_by_approval", "error",
				"gated tool call not approved",
				"The gated tool call was denied or timed out awaiting approval, so it did not run.",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName})
		}
		return true // skip; the loop continues so the model sees the denial
	default: // pending (already open, re-entered) or unknown (first sight)
		if l.approvals.Status(approvalID) == policy.ApprovalStatus("") {
			l.approvals.RequestApproval(approvalID, execToolName, execArgs, session.ID, core.TurnIDFromCtx(ctx), approvalRequester(session))
		}
		l.suspended = &suspendInfo{approvalID: approvalID, toolName: execToolName, toolCallID: tc.ID}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("tool_call_suspended_for_approval", "warning",
				"turn suspended awaiting operator approval",
				"A gated tool call yielded the turn; it will resume after the operator approves via /api/approvals.",
				map[string]any{"approval_id": approvalID, "tool_call_id": tc.ID, "tool_name": execToolName})
		}
		return true // skip; act/Run unwind and Run returns ErrTurnSuspended
	}
}

// awaitApprovalDecision creates a pending approval for a gated tool call and blocks
// the turn until an operator approves or denies it (or it times out). Approved →
// proceed to execution; denied/timed-out → record a non-error-free tool result the
// model sees next turn and skip execution. The wait resolves on the SAME shared
// ApprovalManager the daemon's /api/approvals routes mutate, so an operator decision
// resumes the turn immediately. It is fail-closed: an unknown, cancelled, or expired
// request never executes the tool.
func (l *Loop) awaitApprovalDecision(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	turnID := core.TurnIDFromCtx(ctx)
	approvalID := syncApprovalID(turnID, execToolName, tc.ID)
	l.approvals.RequestApproval(approvalID, execToolName, execArgs, session.ID, turnID, approvalRequester(session))
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_awaiting_approval", "warning",
			"gated tool call awaiting operator approval",
			"The framework paused a gated tool call and is waiting for the operator to approve or deny it.",
			map[string]any{"approval_id": approvalID, "tool_call_id": tc.ID, "tool_name": execToolName},
		)
	}

	// The wait below blocks on a HUMAN. Both events that conclude it are TIMED from this
	// instant for the same reason tool_call_finished is: a milestone's duration is the gap
	// since the previous event ended, so an operator who took four minutes to decide would be
	// recorded as four minutes of framework latency -- enough on its own to fail the release
	// soak's framework-latency gate, and to point an RCA at the framework for time a person
	// spent thinking. Stamping the wait onto the event that ends it keeps duration_ms meaning
	// the cost of the work the event reports, and starts the next milestone's gap after it.
	waitStarted := time.Now()
	status := l.approvals.Wait(ctx, approvalID)
	if status == policy.ApprovalApproved {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordTimedEvent("tool_call_approved", "ok",
				"gated tool call approved",
				"The operator approved the gated tool call; it will now run.",
				waitStarted, "",
				map[string]any{"approval_id": approvalID, "tool_name": execToolName},
			)
		}
		return false // proceed to execution
	}

	// Denied or timed out: do not execute.
	l.resetReadOnlyExploration()
	output := fmt.Sprintf("Tool %s was not approved by the operator (%s); it did not run. "+
		"Ask the operator to approve it, or choose a different action.", execToolName, status)
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, output, string(status), true, 0)
	l.rememberApprovalRefusal(execToolName, status)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordTimedEvent("tool_call_denied_by_approval", "error",
			"gated tool call not approved",
			"The gated tool call was denied or timed out awaiting approval, so it did not run.",
			waitStarted, "",
			map[string]any{"approval_id": approvalID, "tool_name": execToolName, "decision": string(status)},
		)
	}
	return true // do not execute
}

// approvalRequester reads WHO asked for this turn from the claim the pipeline resolved onto the
// session (stage 8). It is recorded with the approval so the reconciler can rebuild THIS turn's
// authority on resume -- a resume continues the original turn, and without the requester it resolves
// to anonymous/External, gets the approved tool refused, and strands the row under at-most-once.
//
// A zero Requester means unknown (no claim resolved, e.g. a non-channel turn) and is recorded as
// empty. The reconciler must treat empty as unknown rather than build a claim for sender "".
func approvalRequester(session *Session) policy.Requester {
	if session == nil || session.SecurityClaim == nil {
		return policy.Requester{}
	}
	return policy.Requester{
		SenderID: session.SecurityClaim.SenderID,
		Platform: session.SecurityClaim.Channel,
	}
}

// gateApprovalID is the ID the active gate model uses for this call, so an approval
// recorded before the gate runs is the one the gate reads.
func (l *Loop) gateApprovalID(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) string {
	if l.approvals.Async() {
		return resolveAsyncApprovalID(ctx, tc, session.ID, execToolName, execArgs)
	}
	return syncApprovalID(core.TurnIDFromCtx(ctx), execToolName, tc.ID)
}

func syncApprovalID(turnID, toolName, toolCallID string) string {
	return fmt.Sprintf("%s:%s:%s", turnID, toolName, toolCallID)
}
