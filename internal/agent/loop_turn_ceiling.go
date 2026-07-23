// Code organization: part of package agent, split from loop.go (~500-line cap). The ReAct
// turn-ceiling continuation: a run that exhausts its turn budget mid-workflow ASKS the operator
// whether to keep going instead of abandoning the work it has already done.
package agent

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// UserInformer delivers a proactive in-flight message to whoever is driving the turn. It is the
// loop's only channel back to the user mid-run; nil means the run is unattended (an API session, a
// cron trigger, a benchmark), in which case a continuation ask is pointless and the ceiling is
// enforced immediately rather than blocking on a decision nobody will make.
type UserInformer interface {
	Inform(ctx context.Context, message string)
}

// turnCeilingReached reports whether the run must STOP at the turn ceiling. It is the single
// enforcement point shared by think() and reflect() -- the check used to be duplicated in both,
// which is how it drifted into two independent literals.
//
// Reaching the ceiling is a FRAMEWORK budget exhaustion, not a failure of the work: the model is
// mid-workflow with real progress banked. Rather than discard that, the loop asks the operator for
// another allotment and blocks on the answer, holding the run's full ReAct history (tool
// observations included) in memory. Approved -> the budget extends and the run continues where it
// left off. Denied, timed out, or nobody to ask -> the ceiling stands and the caller finalizes
// whatever the run produced.
func (l *Loop) turnCeilingReached(ctx context.Context, session *Session, turn, maxTurns int, phase string) bool {
	if turn <= maxTurns {
		return false
	}
	log.Warn().Str("session", session.ID).Int("turn", turn).Int("max_turns", maxTurns).
		Str("phase", phase).Msg("ReAct loop hit max turn limit")
	// The operator may grant another allotment; only a refusal ends the run.
	return !l.grantTurnContinuation(ctx, session, turn, maxTurns)
}

// errMaxTurnsAt builds the terminal error for an enforced ceiling.
func errMaxTurnsAt(maxTurns int) error {
	return core.NewError(ErrMaxTurns, fmt.Sprintf("exceeded max turns (%d)", maxTurns))
}

// grantTurnContinuation asks the operator to extend the run's turn budget and reports whether the
// extension was granted. It returns false WITHOUT asking when there is no way to ask or no budget
// left to grant, so an unattended run degrades to plain ceiling enforcement instead of stalling on
// a decision that will never come.
func (l *Loop) grantTurnContinuation(ctx context.Context, session *Session, turn, maxTurns int) bool {
	allotment, granted, remaining := l.continuationBudget()
	if l.approvals == nil || !l.approvals.Enabled() || l.informer == nil || remaining <= 0 {
		l.recordCeilingEvent(ctx, "turn_ceiling_enforced", "warning",
			"run stopped at the ReAct turn ceiling",
			"The run exhausted its turn budget and no operator continuation was available, so the work completed so far was finalized rather than discarded.",
			map[string]any{
				"turn": turn, "max_turns": maxTurns,
				"continuations_granted": granted, "continuations_remaining": remaining,
				"reason": ceilingNoAskReason(l.approvals, l.informer, remaining),
			})
		return false
	}

	approvalID := fmt.Sprintf("%s:%s:%d", core.TurnIDFromCtx(ctx), core.TurnContinuationApprovalTool, turn)
	l.approvals.RequestApproval(approvalID, core.TurnContinuationApprovalTool,
		fmt.Sprintf(`{"turns_used":%d,"turns_requested":%d}`, turn-1, allotment),
		session.ID, core.TurnIDFromCtx(ctx), approvalRequester(session))
	l.recordCeilingEvent(ctx, "turn_ceiling_continuation_requested", "warning",
		"run hit the turn ceiling and asked the operator whether to continue",
		"The run exhausted its turn budget mid-workflow. Instead of abandoning the work, it opened a continuation approval and paused for the operator's decision.",
		map[string]any{
			"approval_id": approvalID, "turn": turn, "max_turns": maxTurns,
			"turns_requested": allotment, "continuations_remaining": remaining,
		})
	// Tell the user directly. An approval sitting unseen on /api/approvals is the same as no ask
	// at all, and the run is blocked on it right now.
	l.informer.Inform(ctx, fmt.Sprintf(
		"I have used all %d turns on this task and it is not finished yet. Approve %q to give me %d more turns, or deny it and I will answer with what I have so far.",
		maxTurns, approvalID, allotment))

	status := l.approvals.Wait(ctx, approvalID)
	if status != policy.ApprovalApproved {
		l.recordCeilingEvent(ctx, "turn_ceiling_continuation_declined", "warning",
			"operator did not extend the run past the turn ceiling",
			"The continuation was denied or timed out, so the run stopped at the ceiling and finalized the work completed so far.",
			map[string]any{"approval_id": approvalID, "decision": string(status), "turn": turn})
		return false
	}

	l.mu.Lock()
	l.grantedTurns += allotment
	l.continuations++
	newMax := l.config.MaxTurns + l.grantedTurns
	count := l.continuations
	l.mu.Unlock()

	l.recordCeilingEvent(ctx, "turn_ceiling_continuation_granted", "ok",
		"operator extended the run past the turn ceiling",
		"The operator approved a continuation, so the run resumed from its existing state with an extended turn budget instead of restarting or abandoning the workflow.",
		map[string]any{
			"approval_id": approvalID, "turns_granted": allotment,
			"new_max_turns": newMax, "continuation": count,
		})
	log.Info().Str("session", session.ID).Int("turns_granted", allotment).Int("new_max_turns", newMax).
		Msg("ReAct turn ceiling extended by operator continuation")
	return true
}

// continuationBudget returns the size of one extension, how many have been granted, and how many
// remain. The allotment is the CONFIGURED ceiling so each grant buys the same runway the run
// started with, rather than a second magic number.
func (l *Loop) continuationBudget() (allotment, granted, remaining int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	max := l.config.MaxTurnContinuations
	if max <= 0 {
		max = core.DefaultMaxTurnContinuations
	}
	allotment = l.config.MaxTurns
	if allotment <= 0 {
		allotment = core.DefaultMaxReactTurns
	}
	return allotment, l.continuations, max - l.continuations
}

// effectiveMaxTurns is the ceiling in force right now: the configured budget plus every allotment
// the operator has granted this run. Callers must hold l.mu.
func (l *Loop) effectiveMaxTurnsLocked() int {
	return l.config.MaxTurns + l.grantedTurns
}

// ceilingNoAskReason names WHY no continuation was offered, so an RCA can tell "the operator said
// no" apart from "there was nobody to ask" apart from "the run was already out of extensions".
func ceilingNoAskReason(approvals *policy.ApprovalManager, informer UserInformer, remaining int) string {
	switch {
	case approvals == nil || !approvals.Enabled():
		return "approvals disabled"
	case informer == nil:
		return "unattended run: no channel to ask on"
	case remaining <= 0:
		return "continuation budget exhausted"
	default:
		return "unknown"
	}
}

func (l *Loop) recordCeilingEvent(ctx context.Context, event, status, summary, narrative string, details map[string]any) {
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent(event, status, summary, narrative, details)
	}
}
