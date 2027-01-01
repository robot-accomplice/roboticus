package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/inflight"
)

type inFlightTurnLister interface {
	InFlightTurns() []*inflight.Task
}

func (d *Daemon) activeInFlightTurns() []*inflight.Task {
	if d == nil || d.pipe == nil {
		return nil
	}
	lister, ok := d.pipe.(inFlightTurnLister)
	if !ok {
		return nil
	}
	return lister.InFlightTurns()
}

const interruptedTurnRecoveryWindowHours = 24

// logInFlightTurnsOnShutdown logs each active turn that shutdown is waiting for
// before draining and cancelling background work (KOP-397).
func (d *Daemon) logInFlightTurnsOnShutdown() {
	active := d.activeInFlightTurns()
	if len(active) == 0 {
		return
	}
	log.Info().Int("in_flight_turns", len(active)).Msg("shutdown: waiting for in-flight turns to finish")
	now := time.Now()
	for _, t := range active {
		started := t.CreatedAt
		if t.StartedAt != nil {
			started = *t.StartedAt
		}
		log.Info().
			Str("turn_id", t.TurnID).
			Str("session_id", t.SessionID).
			Str("task_id", t.ID).
			Str("state", t.State.String()).
			Dur("elapsed", now.Sub(started).Round(time.Millisecond)).
			Msg("shutdown: waiting on in-flight turn")
	}
}

// inFlightTurnSummaries formats active pipeline turns for GET /api/runtime/inflight
// and `roboticus daemon inflight` (KOP-397).
func (d *Daemon) inFlightTurnSummaries() []map[string]any {
	active := d.activeInFlightTurns()
	now := time.Now()
	out := make([]map[string]any, 0, len(active))
	for _, t := range active {
		started := t.CreatedAt
		if t.StartedAt != nil {
			started = *t.StartedAt
		}
		out = append(out, map[string]any{
			"task_id":    t.ID,
			"turn_id":    t.TurnID,
			"session_id": t.SessionID,
			"state":      t.State.String(),
			"started_at": started.UTC().Format(time.RFC3339),
			"elapsed_ms": now.Sub(started).Milliseconds(),
		})
	}
	return out
}

// reconcileOrphanedRunningTurns marks any turns left 'running' by a previous
// daemon process as 'interrupted' and records their tool-call evidence so
// notifyInterruptedTurns can inform the operator once without replaying tools (KOP-296).
func (d *Daemon) reconcileOrphanedRunningTurns(ctx context.Context) int {
	if d == nil || d.store == nil {
		return 0
	}
	reconciled, err := d.store.ReconcileOrphanedRunningTurns(ctx, db.CurrentProcessID())
	if err != nil {
		log.Warn().Err(err).Msg("startup: failed to reconcile orphaned running turns")
		return 0
	}
	if len(reconciled) > 0 {
		log.Warn().Int("count", len(reconciled)).Msg("startup: marked orphaned running turns from prior process as interrupted")
	}
	return len(reconciled)
}

// notifyInterruptedTurns checks for recent channel turns that were interrupted by
// a prior shutdown/restart and delivers a one-time notice telling the user their
// message did not finish and can be sent again (KOP-397).
func (d *Daemon) notifyInterruptedTurns(ctx context.Context) int {
	if d == nil || d.store == nil || d.router == nil {
		return 0
	}
	rows, err := d.store.ListPendingInterruptedTurnNotices(ctx, interruptedTurnRecoveryWindowHours)
	if err != nil {
		log.Warn().Err(err).Msg("startup: failed to list interrupted turns for recovery notice")
		return 0
	}
	notified := 0
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		if d.router.GetAdapter(row.Channel) == nil {
			continue
		}
		notice := formatInterruptedTurnNotice(row)
		if err := d.router.SendTo(ctx, row.Channel, channel.OutboundMessage{
			RecipientID: row.ReplyRecipient,
			Platform:    row.Channel,
			Content:     notice,
		}); err != nil {
			log.Warn().Err(err).
				Str("turn_id", row.TurnID).
				Str("channel", row.Channel).
				Msg("startup: failed to send interrupted-turn recovery notice")
			continue
		}
		if err := d.store.MarkInterruptedTurnNotified(ctx, row.ID); err != nil {
			log.Warn().Err(err).Str("turn_id", row.TurnID).Msg("startup: failed to mark interrupted turn notified")
		}
		notified++
	}
	if notified > 0 {
		log.Info().Int("count", notified).Msg("startup: delivered interrupted-turn recovery notices")
	}
	return notified
}

func formatInterruptedTurnNotice(row db.InterruptedTurnRow) string {
	var b strings.Builder
	b.WriteString("I restarted while working on your last message, so it did not finish. No completed tool actions were replayed. Reply to retry the turn, or ignore this message to close it.")
	if snippet := strings.TrimSpace(row.InputContent); snippet != "" {
		if runes := []rune(snippet); len(runes) > 120 {
			snippet = string(runes[:120]) + "..."
		}
		fmt.Fprintf(&b, "\n\nInterrupted message: %q", snippet)
	}
	if se := strings.TrimSpace(row.SideEffectsCommitted); se != "" {
		fmt.Fprintf(&b, "\nTools that already ran before the restart (not replayed): %s.", se)
	}
	return b.String()
}
