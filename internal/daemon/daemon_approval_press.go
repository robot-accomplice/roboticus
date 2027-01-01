// Code organization: part of package daemon, split from daemon_approval_decision.go by
// responsibility (approval buttons and the one decision write both paths share, KOP-310) to honor
// the ~500-line cap.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/approvalstate"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
)

// inboundClaim builds the claim context of an inbound event from claimFacts, the one answer to
// "who is this sender". The message path and the button path both use it, so a press and a typed
// answer from one person resolve to one authority.
func (d *Daemon) inboundClaim(ctx context.Context, msg channel.InboundMessage) *pipeline.ChannelClaimContext {
	facts := d.claimFacts(ctx, msg.Platform, msg.SenderID, msg.ChatID)
	return &pipeline.ChannelClaimContext{
		SenderID:             msg.SenderID,
		ChatID:               msg.ChatID,
		Platform:             msg.Platform,
		SenderInAllowlist:    facts.SenderInAllowlist,
		AllowlistConfigured:  facts.AllowlistConfigured,
		TrustedSenderIDs:     facts.TrustedSenderIDs,
		OperatorSenderIDs:    facts.OperatorSenderIDs,
		PreResolvedPrincipal: facts.PreResolvedPrincipal,
		SenderAuth:           msg.SenderAuth,
	}
}

// claimIsOperator resolves the claim against the OPERATOR's configured policy, exactly as /admit
// does, so an allowlisted operator is recognized and a stranger is not.
func (d *Daemon) claimIsOperator(claim *pipeline.ChannelClaimContext) bool {
	return pipeline.ResolveSecurityClaim(
		pipeline.AuthorityChannel, claim, core.ClaimSecurityConfigFromConfig(d.cfg)).Authority == core.AuthorityOperator
}

// attemptedStatus names the status a decision would have set, for the refusal trail.
func attemptedStatus(decision channel.ApprovalDecision) string {
	if decision == channel.ApprovalDecisionDeny {
		return string(policy.ApprovalDenied)
	}
	return string(policy.ApprovalApproved)
}

// recordApprovalRefusal writes one refusal to the audit trail and the log. A failed write is
// logged, never fatal: the refusal itself already happened.
func (d *Daemon) recordApprovalRefusal(ctx context.Context, repo *db.ApprovalsRepository, ref db.ApprovalRefusal) {
	log.Warn().Str("approval_id", ref.ApprovalID).Str("press_token", ref.PressToken).
		Str("attempted", ref.Attempted).Str("channel", ref.Channel).Str("actor", ref.Actor).
		Str("reason", ref.Reason).Msg("approval decision refused")
	if err := repo.RecordApprovalRefusal(ctx, ref); err != nil {
		log.Error().Err(err).Str("approval_id", ref.ApprovalID).
			Msg("could not record the refused approval decision in the audit trail")
	}
}

// decideApproval applies one decision to one pending row. The typed answer and the button press
// both end here, and this calls the same ApprovalManager.Approve/Deny the API calls, so there is
// one decision path. It returns the text to show and whether the request is now decided.
//
// THE AUDIT RECORD. The manager writes decided_by and decided_at on the row. decided_by is
// "operator_chat:<channel>:<sender>", so every decision names its channel, identity and time. A
// button press keeps the operator_chat prefix: approvals.approvers lists ids in that form, and a
// new prefix would make a listed operator's press refuse.
func (d *Daemon) decideApproval(ctx context.Context, repo *db.ApprovalsRepository, row db.ApprovalRow, decision channel.ApprovalDecision, platform, senderID string) (string, bool) {
	operator := fmt.Sprintf("operator_chat:%s:%s", platform, senderID)

	// Rehydrate the row. After a restart the in-memory map is empty, so the decision would be
	// refused as "not found" even though the request is live in the database. This is the same
	// one rehydration point the operator surfaces call, so the parse of the stored timestamp and
	// the shape of a restored request are decided once.
	d.approvalMgr.RestorePendingApproval(approvalstate.PendingApproval{
		ID: row.ID, ToolName: row.ToolName, ToolInput: row.ToolInput, SessionID: row.SessionID,
		RequesterSenderID: row.RequesterSenderID, RequesterPlatform: row.RequesterPlatform,
		TimeoutAt: row.TimeoutAt,
	})

	var err error
	if decision == channel.ApprovalDecisionDeny {
		err = d.approvalMgr.Deny(row.ID, operator, "denied in chat by the operator")
	} else {
		err = d.approvalMgr.Approve(row.ID, operator)
	}
	if err != nil {
		log.Warn().Err(err).Str("approval_id", row.ID).Str("operator", operator).
			Msg("approval decision: refused by the manager")
		// A refusal for approvals.approvers is recorded by the manager's persister. Any other
		// refusal here is a request decided between the read and the write: a second decision.
		if !errors.Is(err, policy.ErrApproverNotAllowed) {
			d.recordApprovalRefusal(ctx, repo, db.ApprovalRefusal{ApprovalID: row.ID,
				Attempted: attemptedStatus(decision), Channel: platform, Actor: senderID, Reason: db.RefusalNotPending})
		}
		return fmt.Sprintf("I could not record that: %v", err), false
	}
	log.Info().Str("approval_id", row.ID).Str("tool", row.ToolName).Str("decided_by", operator).
		Str("decision", attemptedStatus(decision)).Msg("approval decided in chat")
	if decision == channel.ApprovalDecisionDeny {
		return fmt.Sprintf("Understood. I will not run %s.", row.ToolName), true
	}
	// The reconciler resumes the suspended turn and the agent reports the outcome itself. Saying
	// more here would put framework words where the agent's own words belong.
	return fmt.Sprintf("Approved. Running %s now.", row.ToolName), true
}

// handleApprovalPress decides a press of an Approve or Reject button (KOP-310).
//
// REPLAY. The button names its request by a token. Only a PENDING row can match, so a second
// press, a press redelivered after the decision, or a copied button finds nothing and is refused.
//
// SPOOFING. The presser is the platform's own user id. Authority is resolved from it exactly as
// for a typed answer, so a button pressed by anyone but an operator decides nothing.
//
// Every refusal is written to approval_decision_refusals with channel, identity and time.
func (d *Daemon) handleApprovalPress(ctx context.Context, msg channel.InboundMessage) {
	press := *msg.ApprovalPress
	if d.approvalMgr == nil || d.store == nil {
		return
	}
	repo := db.NewApprovalsRepository(d.store)
	refusal := db.ApprovalRefusal{PressToken: press.Token, Attempted: attemptedStatus(press.Decision),
		Channel: msg.Platform, Actor: msg.SenderID}

	rows, err := repo.ListPending(ctx)
	if err != nil {
		log.Error().Err(err).Msg("approval press: could not read the pending queue")
		d.answerApprovalPress(ctx, msg, "I could not read the waiting requests. Nothing was decided.", false)
		return
	}
	row, found := pendingWithToken(rows, press.Token)
	if !found {
		refusal.Reason = db.RefusalNotPending
		d.recordApprovalRefusal(ctx, repo, refusal)
		d.answerApprovalPress(ctx, msg, "This request is no longer waiting. Nothing was run.", true)
		return
	}
	refusal.ApprovalID = row.ID
	if !d.claimIsOperator(d.inboundClaim(ctx, msg)) {
		refusal.Reason = db.RefusalNotOperator
		d.recordApprovalRefusal(ctx, repo, refusal)
		d.answerApprovalPress(ctx, msg, "Only an operator can decide this request.", false)
		return
	}
	text, decided := d.decideApproval(ctx, repo, row, press.Decision, msg.Platform, msg.SenderID)
	d.answerApprovalPress(ctx, msg, text, decided)
}

// pendingWithToken finds the one waiting row a button names. A token that matches more than one
// row selects nothing: deciding the wrong call is the harm the gate exists to prevent.
func pendingWithToken(rows []db.ApprovalRow, token string) (db.ApprovalRow, bool) {
	var match []db.ApprovalRow
	for _, r := range rows {
		if channel.ApprovalPressToken(r.ID) == strings.TrimSpace(token) {
			match = append(match, r)
		}
	}
	if len(match) != 1 {
		return db.ApprovalRow{}, false
	}
	return match[0], true
}

// answerApprovalPress shows the outcome on the connector that carried the press.
func (d *Daemon) answerApprovalPress(ctx context.Context, msg channel.InboundMessage, text string, final bool) {
	if d.router == nil {
		return
	}
	answerer, ok := d.router.Adapters()[msg.Platform].(channel.ApprovalPressAnswerer)
	if !ok {
		log.Warn().Str("platform", msg.Platform).Msg("approval press: the connector cannot show the outcome")
		return
	}
	if err := answerer.AnswerApprovalPress(ctx, msg.ChatID, msg.SenderID, *msg.ApprovalPress, text, final); err != nil {
		log.Warn().Err(err).Str("platform", msg.Platform).Msg("approval press: could not show the outcome")
	}
}

// reaskOnDecidingChannels handles an answer that arrived on a channel that cannot decide (email).
// The answer is recorded as a refusal, and each request it would have answered is asked again on
// the channels that can decide.
func (d *Daemon) reaskOnDecidingChannels(ctx context.Context, repo *db.ApprovalsRepository, rows []db.ApprovalRow, decision channel.ApprovalDecision, msg channel.InboundMessage) {
	for _, row := range rows {
		d.recordApprovalRefusal(ctx, repo, db.ApprovalRefusal{ApprovalID: row.ID,
			Attempted: attemptedStatus(decision), Channel: msg.Platform, Actor: msg.SenderID,
			Reason: db.RefusalChannelCannotDecide})
		d.approvalMgr.RestorePendingApproval(approvalstate.PendingApproval{
			ID: row.ID, ToolName: row.ToolName, ToolInput: row.ToolInput, SessionID: row.SessionID,
			RequesterSenderID: row.RequesterSenderID, RequesterPlatform: row.RequesterPlatform,
			TimeoutAt: row.TimeoutAt,
		})
		if !d.approvalMgr.Renotify(row.ID) {
			log.Warn().Str("approval_id", row.ID).Msg("approval answer by email: the question could not be asked again")
		}
	}
}
