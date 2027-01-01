// Code organization: agency standing-block surfacing and operator outcome
// notification helpers split from daemon_agency.go (~500-line cap, KOP-45).
package daemon

import (
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/api"
	"roboticus/internal/core"
)

// agencyStandingBlockOutcome is the outcome label for a recurring agency block
// that has crossed the standing-block threshold. It rides the same operator
// notification seam as other agency outcomes so notification_policy gating and
// the dashboard event topic apply uniformly.
const agencyStandingBlockOutcome = "standing_block"

// surfaceStandingBlocks feeds this cycle's blocked decisions to the in-memory
// streak tracker and emits ONE operator notification per candidate whose block
// just became standing (blocked for standingBlockThreshold consecutive cycles).
// This closes the silent-suppression gap where a recurring blocked proposal —
// e.g. a starved scheduler catch-up rejected every cadence with "candidate
// action class is not allowed" — never reached the operator despite
// notification_policy=every_action. The tracker dedupes: a key stays silent
// after notifying until its block clears and recurs.
func (d *Daemon) surfaceStandingBlocks(results []agency.EvaluationResult) {
	if d == nil || d.standingBlockState == nil {
		return
	}
	decisions := make([]agency.Decision, 0, len(results))
	byKey := make(map[agency.StandingBlockKey]agency.Decision, len(results))
	for _, result := range results {
		decisions = append(decisions, result.Decision)
		if result.Decision.Disposition == agency.DispositionBlocked {
			byKey[agency.StandingBlockKeyForDecision(result.Decision)] = result.Decision
		}
	}

	d.agencyLoopMu.Lock()
	crossed := d.standingBlockState.RecordCycle(decisions)
	d.agencyLoopMu.Unlock()

	for _, key := range crossed {
		decision := byKey[key]
		log.Warn().
			Str("candidate_id", decision.CandidateID).
			Str("scope", decision.Scope).
			Str("action_class", decision.ActionClass).
			Str("reason", decision.Reason).
			Int("threshold_cycles", agency.StandingBlockThreshold).
			Msg("agency proposal blocked for consecutive cycles; surfacing standing block to operator")
		d.publishAgencyOutcome(
			agency.EvaluationResult{Decision: decision},
			agencyStandingBlockOutcome,
			decision.Reason,
		)
	}
}

func (d *Daemon) publishAgencyOutcome(result agency.EvaluationResult, outcome, detail string) {
	cfg := d.currentConfig()
	if d == nil || cfg == nil || d.eventBus == nil || cfg.Agency.NotificationPolicy == core.AgencyNotificationSilentAudit {
		return
	}
	payload := map[string]any{
		"audit_id":      result.AuditID,
		"candidate_id":  result.Decision.CandidateID,
		"summary":       result.Decision.Summary,
		"scope":         result.Decision.Scope,
		"action_class":  result.Decision.ActionClass,
		"disposition":   result.Decision.Disposition,
		"outcome":       outcome,
		"detail":        detail,
		"policy":        cfg.Agency.NotificationPolicy,
		"origin":        "runtime",
		"operator_text": agencyOutcomeOperatorText(result.Decision, outcome, detail),
	}
	d.eventBus.PublishEvent("agency.outcome", payload)
	d.eventBus.NotifyTopicChanged(api.TopicAgency)
}

func agencyOutcomeOperatorText(decision agency.Decision, outcome, detail string) string {
	summary := strings.TrimSpace(decision.Summary)
	if summary == "" {
		summary = strings.TrimSpace(decision.CandidateID)
	}
	switch outcome {
	case "executed":
		return fmt.Sprintf("Agency action completed: %s", summary)
	case agency.OutcomeParked:
		if strings.TrimSpace(detail) != "" {
			return fmt.Sprintf("Agency parked an item that isn't making progress: %s (%s)", summary, strings.TrimSpace(detail))
		}
		return fmt.Sprintf("Agency parked an item that isn't making progress: %s", summary)
	case "execution_failed":
		if strings.TrimSpace(detail) == "" {
			return fmt.Sprintf("Agency action failed: %s", summary)
		}
		return fmt.Sprintf("Agency action failed: %s (%s)", summary, strings.TrimSpace(detail))
	case "execution_skipped_no_runner":
		return fmt.Sprintf("Agency action was not executed because the runtime pipeline runner is unavailable: %s", summary)
	case agencyRegateRefusedOutcome:
		return fmt.Sprintf("Agency action was refused because the current policy no longer admits it: %s", summary)
	case agencyYieldedToTurnOutcome:
		return fmt.Sprintf("Agency action deferred while an interactive turn uses the local model: %s", summary)
	case agencyBudgetPausedOutcome:
		if strings.TrimSpace(detail) != "" {
			return fmt.Sprintf("Agency paused by cloud spend guard: %s (%s)", summary, strings.TrimSpace(detail))
		}
		return fmt.Sprintf("Agency paused by cloud spend guard: %s", summary)
	case agencyStandingBlockOutcome:
		if strings.TrimSpace(detail) != "" {
			return fmt.Sprintf("Agency proposal has been blocked for %d straight cycles and isn't recovering: %s (%s)", agency.StandingBlockThreshold, summary, strings.TrimSpace(detail))
		}
		return fmt.Sprintf("Agency proposal has been blocked for %d straight cycles and isn't recovering: %s", agency.StandingBlockThreshold, summary)
	default:
		if strings.TrimSpace(detail) == "" {
			return fmt.Sprintf("Agency action outcome %s: %s", outcome, summary)
		}
		return fmt.Sprintf("Agency action outcome %s: %s (%s)", outcome, summary, strings.TrimSpace(detail))
	}
}
