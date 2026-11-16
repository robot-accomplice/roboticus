package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/policy"
	"kopos/internal/db"
)

// The manager records a refused decision only through this optional interface. If the method
// signature drifts, a type assertion would fail quietly and refusals would stop reaching the log;
// this line makes that drift a build failure instead.
var _ policy.ApprovalRefusalRecorder = approvalPersister{}

// approvalPersister adapts the db approvals repository to policy.ApprovalPersister so
// the in-memory ApprovalManager mirrors its request/decision lifecycle to state.db for
// audit and cross-restart observability. Best-effort by contract: every failure is
// logged and swallowed so approval never becomes dependent on DB availability — the
// in-memory manager remains the source of truth for the live decision.
type approvalPersister struct {
	repo *db.ApprovalsRepository
}

func (p approvalPersister) Create(id, toolName, toolInput, sessionID, timeoutAt, requesterSenderID, requesterPlatform, matchedRule string) {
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

// RefuseDecision records a decision the manager refused because the operator is not in
// approvals.approvers (KOP-374). It is a log record, not a row: the refusal is also kept on the
// in-memory request, and the request stays pending, so no approvals row changes.
func (p approvalPersister) RefuseDecision(id, attempted, operator string) {
	log.Warn().Str("approval_id", id).Str("attempted", attempted).Str("operator", operator).
		Msg("refused an approval decision from an operator outside approvals.approvers")
}

// wireApprovalPersistence installs durable approval persistence on the manager and
// reconciles any pending rows orphaned by a prior restart (the synchronous model does
// not resume a pending turn across a restart, so leftover pendings are marked
// timed_out rather than lingering as false "waiting" rows). No-op without a store.
func (b *daemonBuilder) wireApprovalPersistence() {
	if b.store == nil || b.approvalMgr == nil {
		return
	}
	repo := db.NewApprovalsRepository(b.store)
	// In the synchronous model a pending request's turn does not survive a restart, so orphaned
	// pendings are force-timed-out. In the async (yield-resume) model they MUST be kept: a pending
	// request is a suspended turn still awaiting the operator's decision, and the reconciler resumes
	// it once approved — force-timing-out would silently kill in-flight workflows across a restart.
	if !b.cfg.Approvals.Async {
		if n, err := repo.ExpirePending(context.Background()); err != nil {
			bootAdvisory("failed to reconcile orphaned pending approvals at startup", func() {
				log.Warn().Err(err).Msg("failed to reconcile orphaned pending approvals at startup")
			})
		} else if n > 0 {
			log.Info().Int64("count", n).Msg("reconciled orphaned pending approvals from prior run (marked timed_out)")
		}
	}
	b.approvalMgr.SetPersister(approvalPersister{repo: repo})
}
