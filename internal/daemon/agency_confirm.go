// Code organization: part of package daemon. The principal confirms or declines decisions that
// asked for confirmation, and the agent asks to act alone in classes the principal often
// confirms (dreaming plan phase 3 item 6).
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/pipeline/botcmd"
)

// agencyConfirmRefusedOutcome marks a confirmed decision that the current policy no longer runs.
const agencyConfirmRefusedOutcome = "confirm_refused_regate"

func (b *daemonBuilder) agencyChatHooks() botcmd.AgencyChat {
	return botcmd.AgencyChat{
		IdeaDecider: func(ctx context.Context, id, decision, reason string) error {
			agencyCfg := b.cfg.Agency
			if cur := b.cfgHolder.Current(); cur != nil {
				agencyCfg = cur.Agency
			}
			err := pipeline.DecideInspirationIdea(ctx, b.store, agencyCfg, id, decision, reason)
			if err == nil && b.store != nil {
				outcome := "dismissed"
				if decision == "accepted" || decision == "accept" {
					outcome = "acted"
				}
				_ = db.NewAgencyCommitmentRepository(b.store).RecordInitiativeEvent(ctx, core.AgencyInitiativeEvent{
					TriggerSource: "proactive idea",
					CommitmentID:  id,
					ActionClass:   "outreach_feedback",
					Outcome:       outcome,
				})
			}
			return err
		},
		DecisionAnswerer: b.answerAgencyDecisionHook,
		GrantAnswerer: func(ctx context.Context, id string, grant bool, reason string) (string, error) {
			return pipeline.AnswerGrantRequest(ctx, b.store, id, grant, reason)
		},
		RuleAnswerer: func(ctx context.Context, id string, confirm bool, reason string) (string, error) {
			return pipeline.AnswerRuleProposal(ctx, b.store, id, confirm, reason)
		},
	}
}

func (b *daemonBuilder) answerAgencyDecisionHook(ctx context.Context, id string, confirm bool, reason string) (string, error) {
	if b.daemonRef == nil {
		return "", errors.New("daemon runtime unavailable")
	}
	return b.daemonRef.answerAgencyDecision(ctx, id, confirm, reason)
}

// answerAgencyDecision records the principal's confirm or decline on a decision that waits for
// one. A confirmed decision runs once, in the background, after a re-check against the current
// config and bounds; the re-check still refuses a block, a propose_only answer and a class with
// no executor. It returns a sentence for the operator.
func (d *Daemon) answerAgencyDecision(ctx context.Context, idOrPrefix string, confirm bool, reason string) (string, error) {
	cur := d.currentConfig()
	if d == nil || d.store == nil || cur == nil {
		return "", errors.New("agency runtime is unavailable")
	}
	repo := db.NewAgencyRepository(d.store)
	id, err := repo.ResolveDecisionID(ctx, idOrPrefix)
	if err != nil {
		return "", err
	}
	rec, err := repo.DecisionByID(ctx, id)
	if err != nil {
		return "", err
	}
	answer := db.ConfirmationDeclined
	if confirm {
		answer = db.ConfirmationConfirmed
	}
	if err := repo.SetConfirmation(ctx, id, answer, reason); err != nil {
		return "", err
	}
	feedbackOutcome := "dismissed"
	if confirm {
		feedbackOutcome = "acted"
	}
	_ = db.NewAgencyCommitmentRepository(d.store).RecordInitiativeEvent(ctx, core.AgencyInitiativeEvent{
		TriggerSource: "proactive idea",
		CommitmentID:  id,
		ActionClass:   "decision_feedback",
		Outcome:       feedbackOutcome,
	})
	result := agency.EvaluationResult{Decision: decisionFromRecord(rec), AuditID: id, Outcome: rec.Outcome}
	if !confirm {
		d.publishAgencyOutcome(result, db.ConfirmationDeclined, reason)
		return "Declined: " + rec.Summary, nil
	}
	bounds, err := db.NewAgencyBoundsRepository(d.store).ListBounds(ctx)
	if err != nil {
		d.updateAgencyDecisionOutcome(ctx, id, agencyConfirmRefusedOutcome)
		return "", fmt.Errorf("confirmed, but not run: agency bounds could not be read: %w", err)
	}
	ok, why := agency.ConfirmedDecisionMayRun(agency.NewPolicy(cur.Agency), agencyCandidateFromDecision(result.Decision), bounds)
	if !ok {
		d.updateAgencyDecisionOutcome(ctx, id, agencyConfirmRefusedOutcome)
		d.publishAgencyOutcome(result, agencyConfirmRefusedOutcome, why)
		return "Confirmed, but not run: the current policy refuses it (" + why + ").", nil
	}
	runCtx := d.runtimeCtx
	if runCtx == nil {
		runCtx = context.Background()
	}
	runCtx = core.WithDBWriter(runCtx, core.DBWriterAgency)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runAgencyDecision(runCtx, result)
	}()
	return "Confirmed. Running: " + rec.Summary, nil
}

// decisionFromRecord rebuilds a decision from its audit row, with its evidence and risk basis.
func decisionFromRecord(rec db.AgencyDecisionRecord) agency.Decision {
	d := agency.Decision{
		CandidateID: rec.CandidateID, Summary: rec.Summary, Scope: rec.Scope,
		ActionClass: rec.ActionClass, Disposition: rec.Disposition, Reason: rec.Reason,
	}
	if err := json.Unmarshal([]byte(rec.EvidenceJSON), &d.EvidenceRefs); err != nil {
		log.Warn().Err(err).Str("agency_audit_id", rec.ID).Msg("agency decision evidence unreadable")
	}
	if err := json.Unmarshal([]byte(rec.BasisJSON), &d.Basis); err != nil {
		log.Warn().Err(err).Str("agency_audit_id", rec.ID).Msg("agency decision basis unreadable")
	}
	return d
}

// requestAgencyGrants asks the principal to let the agent act alone in each class that passed
// the agency.earned_autonomy thresholds. The agent only asks: nothing widens until the principal
// grants it. Each request is recorded, and sent through the outreach bounds when outreach is on.
func (d *Daemon) requestAgencyGrants(ctx context.Context, now time.Time) {
	cur := d.currentConfig()
	if d == nil || cur == nil || d.store == nil {
		return
	}
	cfg := cur.Agency
	if !cfg.Enabled || cfg.Paused || !cfg.EarnedAutonomy.Enabled {
		return
	}
	repo := db.NewAgencyRepository(d.store)
	since := now.Add(-time.Duration(cfg.EarnedAutonomy.WindowDays) * 24 * time.Hour)
	answers, err := repo.AnswersSince(ctx, since)
	if err != nil {
		log.Warn().Err(err).Msg("agency grant requests: answers unreadable")
		return
	}
	blocked, err := repo.BlockedGrantClasses(ctx, since)
	if err != nil {
		log.Warn().Err(err).Msg("agency grant requests: open requests unreadable")
		return
	}
	bounds, err := db.NewAgencyBoundsRepository(d.store).ListBounds(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("agency grant requests: bounds unreadable")
		return
	}
	for _, a := range answers {
		ca := agency.ClassAnswers{ActionClass: a.ActionClass, Confirmed: a.Confirmed, Declined: a.Declined}
		if !agency.GrantRequestReady(cfg.EarnedAutonomy, ca, bounds, blocked) {
			continue
		}
		id, err := repo.InsertGrantRequest(ctx, a.ActionClass, a.Confirmed, a.Declined)
		if err != nil {
			log.Warn().Err(err).Str("action_class", a.ActionClass).Msg("agency grant request not recorded")
			continue
		}
		log.Info().Str("action_class", a.ActionClass).Str("grant_request_id", id).Int("confirmed", a.Confirmed).Int("declined", a.Declined).Msg("agency grant requested")
	}
	// Send every open request, new or held back on an earlier cycle; each is sent once.
	pending, err := repo.PendingGrantRequests(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("agency grant requests: pending requests unreadable")
		return
	}
	for _, g := range pending {
		d.sendGrantRequest(ctx, cfg, g.ID, agency.ClassAnswers{ActionClass: g.ActionClass, Confirmed: g.Confirmed, Declined: g.Declined}, now)
	}
}

// sendGrantRequest sends the request inside the outreach bounds and records the attempt.
func (d *Daemon) sendGrantRequest(ctx context.Context, cfg core.AgencyConfig, id string, a agency.ClassAnswers, now time.Time) {
	cur := d.currentConfig()
	if !cfg.Outreach.Enabled || d.router == nil || cur == nil {
		return // the request waits on the dashboard
	}
	o := d.newOutreachSender(cur)
	if err := o.sendGrant(ctx, cfg, id, a, now); err != nil {
		log.Warn().Err(err).Str("grant_request_id", id).Msg("agency grant request not sent")
	}
}
