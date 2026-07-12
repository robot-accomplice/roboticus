// Code organization: part of package daemon. The yield-resume reconciler resumes suspended
// turns whose gated tool call the operator has approved (async approval model). It is the
// durable half of yield-resume: an event-driven approve could resume a warm turn, but only a
// sweep survives a restart, so this is the authoritative driver. Started only when
// approvals.async is enabled.
package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/db"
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
	d.sweepApprovedForResume(ctx)
	ticker := time.NewTicker(approvalReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.sweepApprovedForResume(ctx)
		}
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

// resumeApprovedTurn resumes ONE approved suspended turn: claim atomically (so a concurrent
// sweep resumes exactly once), restore the approval into the in-memory manager (empty after a
// restart) so the loop reads the operator's decision, re-run the turn with the pending call
// seeded, and deliver the answer to the session's origin channel. A turn error releases the
// claim so a later sweep retries instead of stranding the workflow.
func (d *Daemon) resumeApprovedTurn(ctx context.Context, repo *db.ApprovalsRepository, row db.ApprovalRow) {
	won, err := repo.ClaimApprovedForResume(ctx, row.ID)
	if err != nil {
		log.Warn().Err(err).Str("approval", row.ID).Msg("approval reconciler: claim failed")
		return
	}
	if !won {
		return
	}
	if d.approvalMgr != nil {
		d.approvalMgr.RestoreDecided(row.ID, row.ToolName, row.ToolInput, row.SessionID, policy.ApprovalApproved)
	}

	platform, chatID := sessionScope(ctx, d.store, row.SessionID)
	cfg := pipeline.PresetChannel(platform)
	// Resume the EXACT session by id, not by channel scope (the scope lookup is only for delivery).
	cfg.SessionResolution = pipeline.SessionFromBody
	outcome, err := pipeline.RunPipeline(ctx, d.pipe, cfg, pipeline.Input{
		SessionID:        row.SessionID,
		AgentID:          d.cfg.Agent.ID,
		Platform:         platform,
		ChatID:           chatID,
		ResumeApprovalID: row.ID,
	})
	if err != nil {
		// AT-MOST-ONCE: the claim is NOT released on error. The approved (possibly side-effecting)
		// tool runs FIRST in the resumed turn, so a later error (e.g. the continuation inference
		// failing) means the tool likely already executed — and the reloaded session projection
		// drops tool messages, so the framework's own replay guard cannot see the prior run.
		// Re-sweeping would re-seed and DOUBLE-EXECUTE the approved action. So we fail loud and
		// leave the row claimed: the operator sees the action's own effect but no chat answer, and
		// can re-trigger deliberately. Correctness (never double-fire an approved action) over
		// automatic answer recovery.
		log.Error().Err(err).Str("approval", row.ID).Msg("approval reconciler: resumed turn errored after claim; NOT retrying (at-most-once — avoids double-executing the approved tool)")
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
