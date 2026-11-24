// Code organization: part of package agent, split from loop.go (~500-line cap). The daily
// inference-budget ceiling: a run that reaches the configured spend cap stops at once and tells
// whoever is driving it.
package agent

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"
)

// spendCeilingAuthorizer implements llm.SpendAuthorizer for one run. It is installed on the run's
// context, not on the Service: one process serves many runs, and the channel back to whoever is
// driving is a property of the run.
//
// It deliberately mirrors the turn ceiling. Both are the same situation -- a framework budget
// exhausted mid-workflow -- and both now resolve the same way: STOP, finalize the work banked so
// far, and state what stopped. Neither blocks the turn on an operator decision.
type spendCeilingAuthorizer struct {
	loop    *Loop
	session *Session
}

// AuthorizeOverspend always refuses. The budget is a budget: reaching it ends the turn.
//
// WHY THERE IS NO LONGER AN ASK. This used to open an approval and block the inference call on
// ApprovalManager.Wait until the operator answered or approvals.timeout_seconds ran out. The
// timeout is the whole turn budget, so the ask could consume the entire run and still end in a
// stop. Stopping now costs nothing and produces the same outcome in every measured case.
func (a *spendCeilingAuthorizer) AuthorizeOverspend(ctx context.Context, spent, budget float64) bool {
	l, session := a.loop, a.session
	l.recordCeilingEvent(ctx, "spend_ceiling_enforced", "warning",
		"run stopped at the daily inference budget",
		"The run reached the configured daily inference spend budget, so it stopped rather than "+
			"spending past the limit.",
		map[string]any{"spent": spent, "budget": budget})

	if l.informer != nil {
		l.informer.Inform(ctx, fmt.Sprintf(
			"I have used $%.2f of my $%.2f daily inference budget and this turn needs another "+
				"model call, so I am stopping here.", spent, budget))
	}
	log.Warn().Str("session", session.ID).Float64("spent", spent).Float64("budget", budget).
		Msg("run stopped at the daily inference budget")
	return false
}
