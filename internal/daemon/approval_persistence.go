package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// approvalPersister adapts the db approvals repository to policy.ApprovalPersister so
// the in-memory ApprovalManager mirrors its request/decision lifecycle to state.db for
// audit and cross-restart observability. Best-effort by contract: every failure is
// logged and swallowed so approval never becomes dependent on DB availability — the
// in-memory manager remains the source of truth for the live decision.
type approvalPersister struct {
	repo *db.ApprovalsRepository
}

func (p approvalPersister) Create(id, toolName, toolInput, sessionID, timeoutAt string) {
	if err := p.repo.Create(context.Background(), db.ApprovalRow{
		ID:        id,
		ToolName:  toolName,
		ToolInput: toolInput,
		SessionID: sessionID,
		TimeoutAt: timeoutAt,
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

// wireApprovalPersistence installs durable approval persistence on the manager and
// reconciles any pending rows orphaned by a prior restart (the synchronous model does
// not resume a pending turn across a restart, so leftover pendings are marked
// timed_out rather than lingering as false "waiting" rows). No-op without a store.
func (b *daemonBuilder) wireApprovalPersistence() {
	if b.store == nil || b.approvalMgr == nil {
		return
	}
	repo := db.NewApprovalsRepository(b.store)
	if n, err := repo.ExpirePending(context.Background()); err != nil {
		log.Warn().Err(err).Msg("failed to reconcile orphaned pending approvals at startup")
	} else if n > 0 {
		log.Info().Int64("count", n).Msg("reconciled orphaned pending approvals from prior run (marked timed_out)")
	}
	b.approvalMgr.SetPersister(approvalPersister{repo: repo})
}
