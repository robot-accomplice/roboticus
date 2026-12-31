package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Turn lifecycle statuses persisted on turns.status (KOP-296).
const (
	TurnStatusRunning     = "running"
	TurnStatusCompleted   = "completed"
	TurnStatusFailed      = "failed"
	TurnStatusInterrupted = "interrupted"
	TurnStatusSuspended   = "suspended"

	InterruptedResolutionRetried = "retried"
	InterruptedResolutionClosed  = "closed"
)

// ErrStaleSessionWriter is returned when a run attempts to write to a session
// whose active_writer_run_id belongs to a different run (KOP-296).
var ErrStaleSessionWriter = errors.New("stale session writer: run is no longer the active writer for this session")

var currentProcessInstanceID = fmt.Sprintf("pid-%d-%d", os.Getpid(), time.Now().UTC().UnixNano())

// CurrentProcessID returns the unique identifier for this daemon/process instance.
func CurrentProcessID() string { return currentProcessInstanceID }

// ClaimSessionWriter sets sessions.active_writer_run_id = runID for sessionID.
func (s *Store) ClaimSessionWriter(ctx context.Context, sessionID, runID string) error {
	if s == nil || sessionID == "" || runID == "" {
		return nil
	}
	_, err := s.ExecContext(ctx,
		`UPDATE sessions SET active_writer_run_id = ? WHERE id = ?`, runID, sessionID)
	return err
}

// VerifySessionWriter reports ErrStaleSessionWriter if sessionID currently has a
// non-empty active_writer_run_id different from runID.
func (s *Store) VerifySessionWriter(ctx context.Context, sessionID, runID string) error {
	if s == nil || sessionID == "" || runID == "" {
		return nil
	}
	return verifySessionWriterQ(ctx, s, sessionID, runID)
}

func verifySessionWriterQ(ctx context.Context, q Querier, sessionID, runID string) error {
	if q == nil || sessionID == "" || runID == "" {
		return nil
	}
	var active string
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(active_writer_run_id, '') FROM sessions WHERE id = ?`, sessionID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("verify session writer: %w", err)
	}
	if active != "" && active != runID {
		return fmt.Errorf("%w (session=%s active=%s caller=%s)", ErrStaleSessionWriter, sessionID, active, runID)
	}
	return nil
}

// ReleaseSessionWriter clears active_writer_run_id only when it still matches runID.
func (s *Store) ReleaseSessionWriter(ctx context.Context, sessionID, runID string) error {
	if s == nil || sessionID == "" || runID == "" {
		return nil
	}
	_, err := s.ExecContext(ctx,
		`UPDATE sessions SET active_writer_run_id = '' WHERE id = ? AND active_writer_run_id = ?`,
		sessionID, runID)
	return err
}

// MarkTurnRunning transitions a newly created turn row to 'running', stores its
// process/channel/input recovery metadata, and claims the session writer fence.
func (s *Store) MarkTurnRunning(ctx context.Context, turnID, sessionID, processID, channelName, replyRecipient, inputContent string) error {
	if s == nil || turnID == "" {
		return nil
	}
	if runes := []rune(inputContent); len(runes) > 500 {
		inputContent = string(runes[:500])
	}
	if _, err := s.ExecContext(ctx,
		`UPDATE turns
		 SET status = ?, process_id = ?, channel = ?, reply_recipient = ?, input_content = ?
		 WHERE id = ?`,
		TurnStatusRunning, processID, channelName, replyRecipient, inputContent, turnID); err != nil {
		return fmt.Errorf("mark turn running: %w", err)
	}
	if sessionID != "" {
		if err := s.ClaimSessionWriter(ctx, sessionID, turnID); err != nil {
			return fmt.Errorf("claim session writer: %w", err)
		}
	}
	return nil
}

// CompleteTurnLifecycle stamps the terminal status and ended_at on a turn row
// and releases the session active-writer fence if still held by this turn.
func (s *Store) CompleteTurnLifecycle(ctx context.Context, turnID, sessionID, status string) error {
	if s == nil || turnID == "" {
		return nil
	}
	if status == "" {
		status = TurnStatusCompleted
	}
	if _, err := s.ExecContext(ctx,
		`UPDATE turns SET status = ?, ended_at = datetime('now') WHERE id = ?`,
		status, turnID); err != nil {
		return fmt.Errorf("complete turn lifecycle: %w", err)
	}
	if sessionID != "" {
		_ = s.ReleaseSessionWriter(ctx, sessionID, turnID)
	}
	return nil
}

// ReconcileOrphanedRunningTurns finds turns left in status='running' by a prior
// process (e.g. SIGKILL / crash), marks them 'interrupted', records a
// turn_interruptions row with tool-call evidence (if not already recorded), and
// appends a diagnostic event so turn diagnostics show the interruption (KOP-296).
func (s *Store) ReconcileOrphanedRunningTurns(ctx context.Context, currentProcessID string) ([]InterruptedTurnRow, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := s.QueryContext(ctx,
		`SELECT id, session_id, COALESCE(process_id, ''),
		        COALESCE(channel, ''), COALESCE(reply_recipient, ''),
		        COALESCE(input_content, ''), created_at
		 FROM turns
		 WHERE status = ? AND COALESCE(process_id, '') != ?
		 ORDER BY created_at ASC`,
		TurnStatusRunning, currentProcessID)
	if err != nil {
		return nil, fmt.Errorf("query orphaned running turns: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type orphan struct {
		turnID, sessionID, procID, ch, recipient, input, createdAt string
	}
	var orphans []orphan
	for rows.Next() {
		var o orphan
		if err := rows.Scan(&o.turnID, &o.sessionID, &o.procID, &o.ch, &o.recipient, &o.input, &o.createdAt); err != nil {
			return nil, err
		}
		orphans = append(orphans, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var reconciled []InterruptedTurnRow
	var firstErr error
	for _, o := range orphans {
		ranTools, incompleteTools := s.summarizeTurnToolCalls(ctx, o.turnID)

		if _, err := s.ExecContext(ctx,
			`UPDATE turns SET status = ?, ended_at = datetime('now') WHERE id = ?`,
			TurnStatusInterrupted, o.turnID); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("mark orphaned turn %s interrupted: %w", o.turnID, err)
			}
			continue
		}
		_ = s.ReleaseSessionWriter(ctx, o.sessionID, o.turnID)

		var existing int
		_ = s.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM turn_interruptions WHERE turn_id = ?`, o.turnID).Scan(&existing)
		interruptionID := NewID()
		reason := fmt.Sprintf("process stopped while turn was running (prior_process=%s)", o.procID)
		if existing == 0 {
			if _, err := s.ExecContext(ctx,
				`INSERT INTO turn_interruptions
				   (id, turn_id, session_id, reason, stage, elapsed_ms,
				    tools_completed, tools_in_flight, side_effects_committed,
				    processes_reaped, reap_ok, quiesced, quiesce_ms,
				    channel, reply_recipient, input_content)
				 VALUES (?, ?, ?, ?, 'crash_recovery', 0, ?, ?, ?, 0, 1, 1, 0, ?, ?, ?)`,
				interruptionID, o.turnID, o.sessionID, reason,
				ranTools, incompleteTools, ranTools,
				o.ch, o.recipient, o.input,
			); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("insert crash turn_interruption for %s: %w", o.turnID, err)
			}
		}

		// Record interruption in turn_diagnostic_events if a diagnostics row exists for this turn.
		var diagExists int
		_ = s.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, o.turnID).Scan(&diagExists)
		if diagExists > 0 {
			if _, err := s.ExecContext(ctx,
				`INSERT INTO turn_diagnostic_events (id, turn_id, seq, event_type, status, operator_summary, user_summary, details_json, created_at)
				 VALUES (?, ?, COALESCE((SELECT MAX(seq) + 1 FROM turn_diagnostic_events WHERE turn_id = ?), 1),
				         'turn_interrupted_recovery', 'warn', ?, ?, ?, datetime('now'))`,
				NewID(), o.turnID, o.turnID,
				"turn marked interrupted at startup after prior process stopped",
				"The daemon restarted while this turn was in flight.",
				fmt.Sprintf(`{"prior_process":%q,"tools_completed":%q,"tools_in_flight":%q}`, o.procID, ranTools, incompleteTools),
			); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("insert turn_interrupted_recovery diagnostic event for %s: %w", o.turnID, err)
			}
		}

		reconciled = append(reconciled, InterruptedTurnRow{
			ID:                   interruptionID,
			TurnID:               o.turnID,
			SessionID:            o.sessionID,
			Channel:              o.ch,
			ReplyRecipient:       o.recipient,
			InputContent:         o.input,
			SideEffectsCommitted: ranTools,
			Reason:               reason,
			CreatedAt:            o.createdAt,
		})
	}
	return reconciled, firstErr
}

func (s *Store) summarizeTurnToolCalls(ctx context.Context, turnID string) (completed, inFlight string) {
	rows, err := s.QueryContext(ctx,
		`SELECT tool_name, COALESCE(status, ''), COALESCE(output, '')
		 FROM tool_calls WHERE turn_id = ? ORDER BY created_at ASC`, turnID)
	if err != nil {
		return "", ""
	}
	defer func() { _ = rows.Close() }()

	var ran, pending []string
	for rows.Next() {
		var name, status, output string
		if err := rows.Scan(&name, &status, &output); err != nil {
			continue
		}
		if strings.TrimSpace(output) != "" || status == "success" || status == "ok" {
			ran = append(ran, name)
		} else {
			pending = append(pending, name)
		}
	}
	return strings.Join(ran, ", "), strings.Join(pending, ", ")
}

// ResolveInterruptedTurn records an operator's explicit choice ('retried' or
// 'closed') for an interrupted turn (KOP-296).
func (s *Store) ResolveInterruptedTurn(ctx context.Context, turnID, resolution string) error {
	if s == nil || turnID == "" {
		return nil
	}
	if resolution != InterruptedResolutionRetried && resolution != InterruptedResolutionClosed {
		return fmt.Errorf("invalid interrupted turn resolution %q: want %q or %q",
			resolution, InterruptedResolutionRetried, InterruptedResolutionClosed)
	}
	_, err := s.ExecContext(ctx,
		`UPDATE turn_interruptions SET resolution = ? WHERE turn_id = ?`, resolution, turnID)
	return err
}

// CountRunningTurns returns the number of turns currently in status='running'.
func (s *Store) CountRunningTurns(ctx context.Context) (int, error) {
	if s == nil {
		return 0, nil
	}
	var cnt int
	err := s.QueryRowContext(ctx, `SELECT COUNT(*) FROM turns WHERE status = 'running'`).Scan(&cnt)
	return cnt, err
}

// HasRecentHumanTurn reports whether any non-autonomous turn was created within window.
func (s *Store) HasRecentHumanTurn(ctx context.Context, window time.Duration) bool {
	if s == nil {
		return false
	}
	cutoff := time.Now().UTC().Add(-window).Format("2006-01-02 15:04:05")
	var cnt int
	err := s.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM turns
		WHERE channel NOT IN ('agency', 'cron', 'heartbeat', 'system')
		  AND created_at >= ?`, cutoff).Scan(&cnt)
	return err == nil && cnt > 0
}

// RecordHeartbeatTaskResult persists one heartbeat task execution outcome to
// heartbeat_task_results (RCA trail + mechanic wiring evidence).
func (s *Store) RecordHeartbeatTaskResult(ctx context.Context, taskName string, success bool, message, metricsJSON string) error {
	if s == nil || strings.TrimSpace(taskName) == "" {
		return nil
	}
	okInt := 0
	if success {
		okInt = 1
	}
	_, err := s.ExecContext(ctx,
		`INSERT INTO heartbeat_task_results (id, task_name, success, message, metrics_json)
		 VALUES (?, ?, ?, ?, ?)`,
		NewID(), strings.TrimSpace(taskName), okInt, message, metricsJSON)
	return err
}
