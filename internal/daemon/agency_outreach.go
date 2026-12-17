// Code organization: part of package daemon. Unasked proposal messages to the operator
// (dreaming plan phase 3 item 3).
package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agency"
	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/db"
)

// sendAgencyOutreach sends the operator each idea that this cycle proposed, inside the
// agency.outreach bounds. Every attempt is recorded in agency_outreach with its outcome and
// reason; a held idea stays pending and can go on a later cycle.
func (d *Daemon) sendAgencyOutreach(ctx context.Context, results []agency.EvaluationResult) {
	cur := d.currentConfig()
	if d == nil || cur == nil || d.store == nil {
		return
	}
	cfg := cur.Agency
	if !cfg.Enabled || !cfg.Outreach.Enabled {
		return
	}
	if d.router == nil {
		log.Warn().Msg("agency outreach skipped: no channel router")
		return
	}
	o := outreachSender{
		router:      d.router,
		operatorIDs: cur.Security.OperatorSenderIDs,
		outreach:    db.NewAgencyOutreachRepository(d.store),
		ideas:       db.NewAgencyBoundsRepository(d.store),
		rules:       db.NewAgencyRuleProposalsRepository(d.store),
	}
	now := time.Now()
	for _, r := range results {
		if r.Decision.ActionClass != agency.ActionClassProposeIdea || r.Decision.Disposition != agency.DispositionProposeOnly {
			continue
		}
		ideaID := strings.TrimPrefix(r.Decision.CandidateID, agency.InspirationCandidatePrefix)
		if err := o.send(ctx, cfg, ideaID, now); err != nil {
			log.Warn().Err(err).Str("idea_id", ideaID).Msg("agency outreach failed")
		}
	}
	o.sendPendingRuleProposals(ctx, cfg, now)
}

// outreachSender sends one idea or rule proposal to the operator routes and records the attempt.
type outreachSender struct {
	router      noticeRouter
	operatorIDs []string
	outreach    *db.AgencyOutreachRepository
	ideas       *db.AgencyBoundsRepository
	rules       *db.AgencyRuleProposalsRepository
}

// ruleProposalOutreachLimit bounds pending conversational rule proposals inspected per cycle.
const ruleProposalOutreachLimit = 20

// sendPendingRuleProposals sends any pending conversational agency-rule proposals that have not
// been delivered yet, subject to the same agency.outreach bounds and deduplication log.
func (o outreachSender) sendPendingRuleProposals(ctx context.Context, cfg core.AgencyConfig, now time.Time) {
	if o.rules == nil {
		return
	}
	pending, err := o.rules.PendingProposals(ctx, ruleProposalOutreachLimit)
	if err != nil {
		log.Warn().Err(err).Msg("agency rule proposal outreach: pending proposals unreadable")
		return
	}
	for _, p := range pending {
		text := agency.RuleProposalMessage(p.ID, p.Quote, p.ActionClass, p.Posture, p.Rationale)
		if err := o.sendText(ctx, cfg, "rule:"+p.ID, text, now); err != nil {
			log.Warn().Err(err).Str("rule_proposal_id", p.ID).Msg("agency rule proposal outreach failed")
		}
	}
}

func (o outreachSender) send(ctx context.Context, cfg core.AgencyConfig, ideaID string, now time.Time) error {
	idea, err := o.ideas.GetIdea(ctx, ideaID)
	if err != nil {
		return err
	}
	if idea.Status != "pending" {
		return nil
	}
	return o.sendText(ctx, cfg, ideaID, agency.OutreachMessage(idea), now)
}

// sendText sends one unasked message, keyed by what it is about (an idea id, or "grant:" and a
// request id), inside the outreach bounds. A key is sent once; each attempt is recorded.
func (o outreachSender) sendText(ctx context.Context, cfg core.AgencyConfig, key, text string, now time.Time) error {
	outreach := o.outreach
	already, err := outreach.WasSent(ctx, key)
	if err != nil {
		return err
	}
	if already {
		return nil // sent on an earlier cycle; nothing new to record
	}
	sentToday, lastSent, err := outreach.SentSince(ctx, agency.StartOfLocalDay(now))
	if err != nil {
		return err
	}
	ok, why := agency.OutreachDecision(cfg, now, agency.OutreachState{SentToday: sentToday, LastSent: lastSent})
	if !ok {
		return outreach.Record(ctx, db.AgencyOutreachRow{IdeaID: key, Status: db.OutreachHeld, Reason: why})
	}
	platforms, sendErr := o.sendToOperatorPlatforms(ctx, cfg.Outreach.Platforms, text)
	row := db.AgencyOutreachRow{IdeaID: key, Status: db.OutreachSent, Platforms: strings.Join(platforms, ","), Message: text}
	if sendErr != nil && len(platforms) == 0 {
		row.Status, row.Reason = db.OutreachFailed, sendErr.Error()
	} else if sendErr != nil {
		row.Reason = "some channels failed: " + sendErr.Error()
	}
	return outreach.Record(ctx, row)
}

// sendToOperatorPlatforms sends text to every operator route on an allowed platform (empty =
// all). It returns the platforms that took the message.
func (o outreachSender) sendToOperatorPlatforms(ctx context.Context, allowed []string, text string) ([]string, error) {
	routes := approvalNotifier{router: o.router, operatorIDs: o.operatorIDs}.operatorRoutes()
	var sent []string
	var errs []error
	for _, r := range routes {
		if len(allowed) > 0 && !containsFold(allowed, r.platform) {
			continue
		}
		sendCtx, cancel := context.WithTimeout(ctx, approvalNoticeTimeout)
		err := o.router.SendTo(sendCtx, r.platform, channel.FormattedOutbound(r.platform, r.id, text))
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.platform, err))
			continue
		}
		sent = append(sent, r.platform)
	}
	if len(sent) == 0 && len(errs) == 0 {
		return nil, errors.New("no operator route on an allowed platform (security.operator_sender_ids, agency.outreach.platforms)")
	}
	return sent, errors.Join(errs...)
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), v) {
			return true
		}
	}
	return false
}
