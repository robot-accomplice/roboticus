// Code organization: part of package agent, split from loop.go (~500-line cap). The daily
// inference-budget ceiling: a run that reaches the configured spend cap ASKS the operator what to
// do about this turn instead of silently stopping or silently spending past the cap.
package agent

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
)

// spendCeilingAuthorizer implements llm.SpendAuthorizer for one run. It is installed on the run's
// context, not on the Service: one process serves many runs, and the channel back to whoever is
// driving is a property of the run.
//
// It deliberately mirrors grantTurnContinuation. Both are the same situation -- a framework budget
// exhausted mid-workflow with real progress banked -- and the project already settled how that is
// handled: ask the operator on the ordinary approval queue, tell them directly so the ask is not
// sitting unseen on /api/approvals, and block on the answer. Reusing the shape means the spend
// decision inherits the existing decision, audit and resume-exclusion surfaces rather than growing
// a parallel set of its own.
type spendCeilingAuthorizer struct {
	loop    *Loop
	session *Session
}

// AuthorizeOverspend puts the budget decision to the operator and reports whether to proceed.
//
// Returning false WITHOUT asking when there is no way to ask is the same degradation the turn
// ceiling makes: an unattended run must not stall forever on a decision nobody will make, and for
// a SPEND limit the safe direction when nobody is listening is to stop.
func (a *spendCeilingAuthorizer) AuthorizeOverspend(ctx context.Context, spent, budget float64) bool {
	l, session := a.loop, a.session
	if l.approvals == nil || !l.approvals.Enabled() || l.informer == nil {
		l.recordCeilingEvent(ctx, "spend_ceiling_enforced", "warning",
			"run stopped at the daily inference budget",
			"The run reached the configured daily inference spend budget and there was no operator "+
				"to ask, so it stopped rather than spending past the limit.",
			map[string]any{
				"spent": spent, "budget": budget,
				"reason": ceilingNoAskReason(l.approvals, l.informer, 1),
			})
		return false
	}

	approvalID := fmt.Sprintf("%s:%s", core.TurnIDFromCtx(ctx), core.SpendContinuationApprovalTool)
	l.approvals.RequestApproval(approvalID, core.SpendContinuationApprovalTool,
		fmt.Sprintf(`{"spent":%.4f,"budget":%.2f}`, spent, budget),
		session.ID, core.TurnIDFromCtx(ctx), approvalRequester(session))
	l.recordCeilingEvent(ctx, "spend_ceiling_continuation_requested", "warning",
		"run reached the daily inference budget and asked the operator whether to continue",
		"The run reached the configured daily inference spend budget. Instead of stopping or "+
			"spending past it, it opened an approval and paused for the operator's decision.",
		map[string]any{"approval_id": approvalID, "spent": spent, "budget": budget})

	// State the figures. An operator cannot make a spend decision from a request id alone, and
	// the run is blocked on this answer right now.
	l.informer.Inform(ctx, fmt.Sprintf(
		"I have used $%.2f of my $%.2f daily inference budget and this turn needs another model "+
			"call. Approve %q to continue past the budget, or deny it and I will stop here.",
		spent, budget, approvalID))

	status := l.approvals.Wait(ctx, approvalID)
	if status != policy.ApprovalApproved {
		l.recordCeilingEvent(ctx, "spend_ceiling_continuation_declined", "warning",
			"operator did not authorize spending past the daily inference budget",
			"The overspend was denied or timed out, so the run stopped at the budget.",
			map[string]any{"approval_id": approvalID, "decision": string(status), "spent": spent})
		return false
	}

	l.recordCeilingEvent(ctx, "spend_ceiling_continuation_granted", "ok",
		"operator authorized spending past the daily inference budget",
		"The operator approved the overspend, so the run continued from its existing state.",
		map[string]any{"approval_id": approvalID, "spent": spent, "budget": budget})
	log.Info().Str("session", session.ID).Float64("spent", spent).Float64("budget", budget).
		Msg("operator authorized inference spend past the daily budget")
	return true
}
