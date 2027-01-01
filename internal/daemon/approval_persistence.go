package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/db"
)

// The manager records a refused decision only through this optional interface. If the method
// signature drifts, a type assertion would fail quietly and refusals would stop reaching the log;
// this line makes that drift a build failure instead.
var _ policy.ApprovalRefusalRecorder = approvalPersister{}
var _ policy.ApprovalPageBindingPersister = approvalPersister{}

// approvalPersister adapts the db approvals repository to policy.ApprovalPersister so
// the in-memory ApprovalManager mirrors its request/decision lifecycle to state.db for
// audit and cross-restart observability. Best-effort by contract: every failure is
// logged and swallowed so approval never becomes dependent on DB availability — the
// in-memory manager remains the source of truth for the live decision.
type approvalPersister struct {
	repo *db.ApprovalsRepository
}

func (p approvalPersister) Create(id, toolName, toolInput, sessionID string, timeoutAt time.Time, requesterSenderID, requesterPlatform, matchedRule string) {
	if err := p.repo.Create(context.Background(), db.ApprovalRow{
		ID:        id,
		ToolName:  toolName,
		ToolInput: toolInput,
		SessionID: sessionID,
		TimeoutAt: timeoutAt,
		// WHICH rule asked, so the operator reading the queue can tell their rules apart.
		MatchedRule: matchedRule,
		// WHO asked, so the reconciler can rebuild this turn's claim on resume.
		RequesterSenderID: requesterSenderID,
		RequesterPlatform: requesterPlatform,
	}); err != nil {
		log.Warn().Err(err).Str("approval_id", id).
			Msg("failed to persist approval request (audit only; live decision unaffected)")
	}
}

func (p approvalPersister) Decide(id, status, decidedBy string) {
	if err := p.repo.Decide(context.Background(), id, status, decidedBy); err != nil {
		log.Warn().Err(err).Str("approval_id", id).Str("status", status).
			Msg("failed to persist approval decision (audit only)")
	}
}

// ClaimConsumed stamps resumed_at on an approval the asking turn already acted on, using the SAME
// atomic claim the reconciler uses. One claim mechanism, so an in-process consumer and the
// reconciler can never both win it.
//
// A failed claim is NOT swallowed quietly like the audit writes above: the row stays resumable and
// the reconciler will re-execute the approved tool, so the log names that outcome.
func (p approvalPersister) ClaimConsumed(id string) {
	won, err := p.repo.ClaimApprovedForResume(context.Background(), id)
	if err != nil {
		log.Error().Err(err).Str("approval_id", id).
			Msg("failed to claim an in-process approval; the reconciler may resume and DOUBLE-EXECUTE this tool")
		return
	}
	if !won {
		log.Error().Str("approval_id", id).
			Msg("in-process approval was already claimed or not approved; the tool may run twice")
	}
}

// SetPageBinding persists the sanitized browser page binding for KOP-170.
func (p approvalPersister) SetPageBinding(id, pageBinding string) {
	if err := p.repo.SetPageBinding(context.Background(), id, pageBinding); err != nil {
		log.Warn().Err(err).Str("approval_id", id).
			Msg("failed to persist approval page binding (audit only)")
	}
}

// RefuseDecision records a decision the manager refused because the operator is not in
// approvals.approvers (KOP-374). The request stays pending, so no approvals row changes. The
// refusal goes to approval_decision_refusals, the one trail of refused decisions (KOP-310).
//
// The channel is read from an "operator_chat:<channel>:<sender>" operator. Any other operator
// string came from the API and names no chat channel.
func (p approvalPersister) RefuseDecision(id, attempted, operator string) {
	log.Warn().Str("approval_id", id).Str("attempted", attempted).Str("operator", operator).
		Msg("refused an approval decision from an operator outside approvals.approvers")
	var channelName string
	if rest, ok := strings.CutPrefix(operator, "operator_chat:"); ok {
		channelName, _, _ = strings.Cut(rest, ":")
	}
	if err := p.repo.RecordApprovalRefusal(context.Background(), db.ApprovalRefusal{
		ApprovalID: id, Attempted: attempted, Channel: channelName, Actor: operator, Reason: db.RefusalNotApprover,
	}); err != nil {
		log.Error().Err(err).Str("approval_id", id).
			Msg("could not record the refused approval decision in the audit trail")
	}
}

// wireApprovalPersistence installs durable approval persistence on the manager. No-op
// without a store.
//
// A pending row from a prior run is KEPT. Under yield-resume a pending request is a
// suspended turn still awaiting the operator's decision, and the reconciler resumes it once
// approved, so force-timing-out orphaned pendings at startup would silently kill in-flight
// work across a restart. The old synchronous model did expire them, because its turn could
// not survive a restart at all; that model is gone.
func (b *daemonBuilder) wireApprovalPersistence() {
	if b.store == nil || b.approvalMgr == nil {
		return
	}
	repo := db.NewApprovalsRepository(b.store)
	b.approvalMgr.SetPersister(approvalPersister{repo: repo})
}
