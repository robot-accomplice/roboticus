package daemon

import (
	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
)

// agencyBudgetPausedOutcome marks a decision or loop pause triggered by the
// autonomous paid-cloud spend guard (KOP-50).
const agencyBudgetPausedOutcome = "execution_paused_budget"

// autoPauseAgencyForBudget trips the autonomous-spend circuit guard (KOP-50):
// it pauses agency in runtime config, stops the evaluation loop so no further
// cadence ticks fire, and publishes one operator notification per pause event.
func (d *Daemon) autoPauseAgencyForBudget(reason string) {
	if d == nil {
		return
	}
	d.agencyLoopMu.Lock()
	cur := d.currentConfig()
	if cur == nil || cur.Agency.Paused {
		d.agencyLoopMu.Unlock()
		return
	}
	next := *cur
	next.Agency.Paused = true
	if d.cfgHolder != nil {
		d.cfgHolder.Store(&next)
	} else {
		d.fallbackCfg.Store(&next)
	}
	if d.store != nil {
		d.agencySvc = newAgencyService(&next, d.store, d.embedClient, d.vaultScan)
	}
	if d.agencyLoopCancel != nil {
		d.agencyLoopCancel()
		d.agencyLoopCancel = nil
		d.agencyLoopID++
	}
	d.agencyLoopMu.Unlock()

	log.Warn().Str("reason", reason).Msg("agency auto-paused: paid-cloud spend guard tripped")
	d.publishAgencyOutcome(
		agency.EvaluationResult{
			Decision: agency.Decision{
				CandidateID: "agency-spend-guard",
				Summary:     "Agency loop auto-paused by paid-cloud spend guard",
				Scope:       "agency",
				ActionClass: "budget_guard",
				Disposition: agency.DispositionBlocked,
				Reason:      reason,
			},
		},
		agencyBudgetPausedOutcome,
		reason,
	)
}
