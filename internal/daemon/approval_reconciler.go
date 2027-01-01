// Code organization: part of package daemon. The yield-resume reconciler resumes suspended
// turns whose gated tool call the operator has approved (async approval model). It is the
// durable half of yield-resume: an event-driven approve could resume a warm turn, but only a
// sweep survives a restart, so this is the authoritative driver. Started whenever approvals
// are enforced, because yield-resume is the only approval model.
package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/listen"
	"roboticus/internal/pipeline"
)

// approvalReconcileInterval is how often the reconciler sweeps for approved-but-unresumed
// yield-resume turns. Short enough to resume promptly; the atomic DB claim makes a missed or
// duplicated tick harmless.
const approvalReconcileInterval = 10 * time.Second

// runApprovalReconciler sweeps at startup (catching approvals made while the daemon was down)
// and on a ticker until ctx is cancelled.
func (d *Daemon) runApprovalReconciler(ctx context.Context) {
	log.Info().Dur("interval", approvalReconcileInterval).Msg("yield-resume approval reconciler started")
	d.sweepForResume(ctx)
	ticker := time.NewTicker(approvalReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.sweepForResume(ctx)
		}
	}
}

// sweepForResume drives both resume paths: approved suspended turns (run the approved call and
// deliver) and denied/timed_out suspended turns (deliver the denial reply without executing the tool).
func (d *Daemon) sweepForResume(ctx context.Context) {
	ctx = core.WithDBWriter(ctx, core.DBWriterApprovalReconciler)
	d.expireOverdueApprovals(ctx)
	d.sweepApprovedForResume(ctx)
	d.sweepDeniedForResume(ctx)
}

// expireOverdueApprovals marks pending requests past their timeout as timed_out, so the denied
// sweep that follows resumes their suspended turns.
//
// WHY THIS EXISTS. Under the old synchronous gate, ApprovalManager.Wait expired its own request
// when the turn's wait ran out, and mirrored that decision to the DB. The gate no longer waits, so
// nothing else moves a request off pending. Without this, an approval the operator never answers
// leaves its turn suspended forever and the operator never gets the "not approved" reply.
//
// Two layers, because a request is either warm or cold. The manager holds the in-memory requests of
// this process and mirrors each expiry to the DB through its persister. The repository catches the
// rows whose in-memory entry did not survive a restart.
func (d *Daemon) expireOverdueApprovals(ctx context.Context) {
	if d.approvalMgr != nil {
		if n := d.approvalMgr.ExpireTimedOut(); n > 0 {
			log.Info().Int("count", n).Msg("approval reconciler: expired overdue pending approvals (in memory)")
		}
	}
	if d.store == nil {
		return
	}
	n, err := db.NewApprovalsRepository(d.store).ExpireOverduePending(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("approval reconciler: failed to expire overdue pending approvals")
		return
	}
	if n > 0 {
		log.Info().Int64("count", n).Msg("approval reconciler: expired overdue pending approvals (restored rows)")
	}
}

// sweepDeniedForResume resumes denied/timed_out suspended turns so each delivers its "not approved"
// reply instead of being silently abandoned (ABORT AD-16).
func (d *Daemon) sweepDeniedForResume(ctx context.Context) {
	if d.store == nil || d.pipe == nil {
		return
	}
	repo := db.NewApprovalsRepository(d.store)
	rows, err := repo.ListDeniedUnresumed(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("approval reconciler: failed to list denied-unresumed requests")
		return
	}
	for _, row := range rows {
		d.resumeDeniedTurn(ctx, repo, row)
	}
}

func (d *Daemon) sweepApprovedForResume(ctx context.Context) {
	if d.store == nil || d.pipe == nil {
		return
	}
	repo := db.NewApprovalsRepository(d.store)
	rows, err := repo.ListApprovedUnresumed(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("approval reconciler: failed to list approved-unresumed requests")
		return
	}
	for _, row := range rows {
		d.resumeApprovedTurn(ctx, repo, row)
	}
}

// resumeApprovedTurn resumes ONE approved suspended turn: claim atomically (so a concurrent sweep
// resumes exactly once), then run the shared resume-and-deliver body which restores the decision,
// re-runs the turn with the approved call seeded, and delivers the answer.
func (d *Daemon) resumeApprovedTurn(ctx context.Context, repo *db.ApprovalsRepository, row db.ApprovalRow) {
	won, err := repo.ClaimApprovedForResume(ctx, row.ID)
	if err != nil {
		log.Warn().Err(err).Str("approval", row.ID).Msg("approval reconciler: claim failed")
		return
	}
	if !won {
		return
	}
	d.finishResume(ctx, repo, row, policy.ApprovalApproved)
}

// resumeDeniedTurn resumes ONE denied/timed_out suspended turn so the model records the denial and
// DELIVERS a reply — otherwise the operator's "deny" (or a timeout) silently abandons the turn with
// no answer (ABORT AD-16). The gated tool is NOT executed on this resume: the loop's denied branch
// records the "not approved" result and skips it, so this path is side-effect-free.
func (d *Daemon) resumeDeniedTurn(ctx context.Context, repo *db.ApprovalsRepository, row db.ApprovalRow) {
	won, err := repo.ClaimDeniedForResume(ctx, row.ID)
	if err != nil {
		log.Warn().Err(err).Str("approval", row.ID).Msg("approval reconciler: denied-claim failed")
		return
	}
	if !won {
		return
	}
	d.finishResume(ctx, repo, row, policy.ApprovalStatus(row.Status))
}

// resumePresetFor selects the pipeline preset a parked approval resumes under, from the origin
// platform of the turn that parked it.
//
// A listen-origin turn MUST resume under PresetListen so the AuthorityAmbient pin
// (Ceiling=External, can never rise) survives the resume. Resuming it under PresetChannel loses that
// pin: the channel-nil branch resolves to External today only because a listen turn records no
// requester sender, but its CEILING rises External->Operator, so the ambient safety would rest on an
// unguarded invariant rather than the explicit ambient ceiling.
func resumePresetFor(platform string) pipeline.Config {
	if platform == listen.ListenPlatform {
		return pipeline.PresetListen(platform)
	}
	return pipeline.PresetChannel(platform)
}

// finishResume restores the decision into the in-memory manager (empty after a restart), re-runs the
// suspended turn with the gated call seeded, and delivers the answer to the session's origin channel.
// Shared by the approved and denied/timed_out paths.
func (d *Daemon) finishResume(ctx context.Context, repo *db.ApprovalsRepository, row db.ApprovalRow, status policy.ApprovalStatus) {
	if d.approvalMgr != nil {
		d.approvalMgr.RestoreDecided(row.ID, row.ToolName, row.ToolInput, row.SessionID, status)
		if row.PageBinding != "" {
			d.approvalMgr.SetPageBinding(row.ID, row.PageBinding)
		}
	}

	platform, chatID := sessionScope(ctx, d.store, row.SessionID)
	cfg := resumePresetFor(platform)
	// Resume the EXACT session by id, not by channel scope (the scope lookup is only for delivery).
	cfg.SessionResolution = pipeline.SessionFromBody
	// Rebuild the ORIGINAL requester's claim. A resume CONTINUES that turn, so it must carry that
	// turn's authority. This Input used to carry no Claim at all, and ResolveSecurityClaim(
	// AuthorityChannel, nil) resolves to AuthorityExternal/anonymous -- not an escalation (stageAuthority's
	// only mutation is the threat-caution DOWNGRADE; there is no elevation path, so External is the
	// floor) but the inverse: an operator-APPROVED action resumed anonymous, the approved tool was
	// refused, and under at-most-once the claim is not released -- so the row stayed claimed and the
	// turn stranded.
	//
	// The requester is read from the approval row (migration 091) because it is unreconstructible
	// otherwise: sessions persist no authority or claim, and scope_key is only platform:chatID -- for a
	// group chat the chat is not the sender.
	//
	// UNKNOWN requester (a row predating 091, or a turn with no resolved claim) leaves Claim nil, which
	// resolves anonymous exactly as before. That is the honest answer: we do not know who asked, so we
	// must not invent one -- an invented requester is a worse bug than a refused resume.
	var claim *pipeline.ChannelClaimContext
	if row.RequesterSenderID != "" {
		reqPlatform := row.RequesterPlatform
		if reqPlatform == "" {
			reqPlatform = platform
		}
		facts := d.claimFacts(ctx, reqPlatform, row.RequesterSenderID, chatID)
		claim = &pipeline.ChannelClaimContext{
			SenderID:             row.RequesterSenderID,
			ChatID:               chatID,
			Platform:             reqPlatform,
			AllowlistConfigured:  facts.AllowlistConfigured,
			SenderInAllowlist:    facts.SenderInAllowlist,
			TrustedSenderIDs:     facts.TrustedSenderIDs,
			OperatorSenderIDs:    facts.OperatorSenderIDs,
			PreResolvedPrincipal: facts.PreResolvedPrincipal,
		}
	}
	outcome, err := pipeline.RunPipeline(ctx, d.pipe, cfg, pipeline.Input{
		SessionID:        row.SessionID,
		AgentID:          d.cfg.Agent.ID,
		Platform:         platform,
		ChatID:           chatID,
		Claim:            claim,
		ResumeApprovalID: row.ID,
	})
	if err != nil {
		// AT-MOST-ONCE: the claim is NOT released on error. On the APPROVED path the (possibly
		// side-effecting) tool runs first, and the reloaded session projection drops tool messages, so
		// re-sweeping would re-seed and DOUBLE-EXECUTE the approved action; we fail loud and leave the
		// row claimed. (On the denied path the tool never runs, so this only means the denial reply
		// wasn't delivered on this errored attempt — safe, best-effort.)
		// Dead-letter the stranded turn (AD-15): record why it failed so a permanently-claimed row is
		// VISIBLE and operator-recoverable (ReopenForResume) instead of silently lost. The claim itself
		// stays (at-most-once); only an explicit operator reopen re-runs it.
		// The dead-letter write MUST NOT use ctx. This runs on the daemon runtime context, so
		// the commonest reason a resume fails is that context being cancelled at shutdown --
		// and ExecContext returns ctx.Err() before it touches the driver, so the write that
		// makes the strand recoverable failed exactly when it was needed. The row was left
		// with resumed_at SET and resume_error NULL, which is unreachable from BOTH halves of
		// the recovery path: ListStrandedResumes and ReopenForResume each filter on
		// `resume_error IS NOT NULL`, and ListApprovedUnresumed skips it because it is
		// claimed. An operator-approved high-risk action was lost with no reply, no error,
		// and no recovery short of hand-editing SQLite -- the precise scenario
		// RecordResumeError's own comment says it exists to prevent (AD-15).
		deadLetterCtx, cancelDeadLetter := context.WithTimeout(context.WithoutCancel(ctx), deadLetterWriteTimeout)
		rerr := repo.RecordResumeError(deadLetterCtx, row.ID, err.Error())
		cancelDeadLetter()
		if rerr != nil {
			log.Warn().Err(rerr).Str("approval", row.ID).Msg("approval reconciler: failed to dead-letter the stranded resume")
		}
		log.Error().Err(err).Str("approval", row.ID).Msg("approval reconciler: resumed turn errored after claim; dead-lettered, NOT retrying (at-most-once, avoids double-executing an approved tool)")
		return
	}
	if outcome != nil && outcome.Parked {
		// The resumed turn suspended again on a FURTHER gated call; a new approval opened and will
		// be resumed when approved. This row is consumed; nothing to deliver.
		log.Info().Str("approval", row.ID).Msg("approval reconciler: resumed turn suspended again on a further gated call")
		return
	}
	if outcome != nil && outcome.Content != "" {
		if platform != "" && chatID != "" && d.router != nil {
			d.router.DeliveryQueue().Enqueue(platform, chatID, outcome.Content)
			log.Info().Str("approval", row.ID).Str("platform", platform).Msg("approval reconciler: delivered resumed turn answer")
		} else {
			log.Warn().Str("approval", row.ID).Msg("approval reconciler: resumed turn produced an answer but no delivery target resolved")
		}
	}
}

// sessionScope resolves a session's origin channel (platform, chatID) from its scope_key
// ("platform:chatid") so a resumed answer is delivered where the request came from. Empty when
// the session has no channel scope (e.g. an API/dedicated session), in which case the resumed
// turn still completes and persists but is not pushed to a channel.
func sessionScope(ctx context.Context, store *db.Store, sessionID string) (platform, chatID string) {
	if store == nil || sessionID == "" {
		return "", ""
	}
	var scopeKey string
	row := store.QueryRowContext(ctx, `SELECT COALESCE(scope_key,'') FROM sessions WHERE id = ?`, sessionID)
	if err := row.Scan(&scopeKey); err != nil {
		return "", ""
	}
	parts := strings.SplitN(scopeKey, ":", 2)
	if len(parts) != 2 {
		return "", ""
	}
	return parts[0], parts[1]
}

// deadLetterWriteTimeout bounds the dead-letter write that runs AFTER the daemon's runtime
// context is cancelled. It is deliberately short: shutdown is already in progress, and a
// hung write here would hold the drain open. It only has to outlive one UPDATE by primary key.
const deadLetterWriteTimeout = 5 * time.Second
