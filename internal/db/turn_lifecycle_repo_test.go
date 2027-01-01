package db

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestTurnLifecycle_ForcedKillReconcilesAndRecordsToolEvidence verifies KOP-296:
// a turn left in status='running' by a killed process is marked 'interrupted' on
// next startup, its completed and in-flight tool calls are recorded on
// turn_interruptions, the session writer fence is released, and turn diagnostics
// record the interruption event.
func TestTurnLifecycle_ForcedKillReconcilesAndRecordsToolEvidence(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	repo := NewSessionRepository(store)
	sid := NewID()
	if err := repo.CreateSession(ctx, sid, "duncan", "telegram:1000000001"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turnID := NewID()
	if err := repo.CreateTurn(ctx, turnID, sid); err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	if err := store.MarkTurnRunning(ctx, turnID, sid, "pid-dead-1234", "telegram", "1000000001", "send the status email and create a note"); err != nil {
		t.Fatalf("MarkTurnRunning: %v", err)
	}

	// Simulate mid-turn tool state before SIGKILL: send_email completed with output; create_note was in-flight.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status) VALUES (?, ?, 'send_email', '{}', 'message sent id=42', 'success')`,
		NewID(), turnID); err != nil {
		t.Fatalf("insert completed tool_call: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status) VALUES (?, ?, 'create_note', '{}', '', 'running')`,
		NewID(), turnID); err != nil {
		t.Fatalf("insert incomplete tool_call: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (turn_id, session_id, channel, status, created_at) VALUES (?, ?, 'telegram', 'running', datetime('now'))`,
		turnID, sid); err != nil {
		t.Fatalf("insert turn_diagnostics: %v", err)
	}

	reconciled, err := store.ReconcileOrphanedRunningTurns(ctx, CurrentProcessID())
	if err != nil {
		t.Fatalf("ReconcileOrphanedRunningTurns: %v", err)
	}
	if len(reconciled) != 1 || reconciled[0].TurnID != turnID {
		t.Fatalf("reconciled = %+v, want 1 turn %q", reconciled, turnID)
	}

	var status, endedAt string
	if err := store.QueryRowContext(ctx, `SELECT status, ended_at FROM turns WHERE id = ?`, turnID).Scan(&status, &endedAt); err != nil {
		t.Fatalf("query turns: %v", err)
	}
	if status != TurnStatusInterrupted || endedAt == "" {
		t.Fatalf("turn (status, ended_at) = (%q, %q), want interrupted + non-empty ended_at", status, endedAt)
	}

	var activeWriter string
	if err := store.QueryRowContext(ctx, `SELECT active_writer_run_id FROM sessions WHERE id = ?`, sid).Scan(&activeWriter); err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	if activeWriter != "" {
		t.Fatalf("active_writer_run_id = %q, want empty after crash reconciliation", activeWriter)
	}

	var toolsDone, toolsInFlight, sideEffects string
	if err := store.QueryRowContext(ctx,
		`SELECT tools_completed, tools_in_flight, side_effects_committed FROM turn_interruptions WHERE turn_id = ?`, turnID).
		Scan(&toolsDone, &toolsInFlight, &sideEffects); err != nil {
		t.Fatalf("query turn_interruptions: %v", err)
	}
	if toolsDone != "send_email" || toolsInFlight != "create_note" || sideEffects != "send_email" {
		t.Fatalf("interruption tool evidence = (done=%q, inflight=%q, side=%q), want (send_email, create_note, send_email)", toolsDone, toolsInFlight, sideEffects)
	}

	var diagEventCount int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = 'turn_interrupted_recovery'`, turnID).
		Scan(&diagEventCount); err != nil {
		t.Fatalf("query turn_diagnostic_events: %v", err)
	}
	if diagEventCount != 1 {
		t.Fatalf("turn_interrupted_recovery diagnostic events = %d, want 1", diagEventCount)
	}

	// Second reconciliation must be idempotent.
	again, err := store.ReconcileOrphanedRunningTurns(ctx, CurrentProcessID())
	if err != nil || len(again) != 0 {
		t.Fatalf("second reconcile = (%v, %v), want empty", again, err)
	}

	// Operator explicit resolution.
	if err := store.ResolveInterruptedTurn(ctx, turnID, InterruptedResolutionClosed); err != nil {
		t.Fatalf("ResolveInterruptedTurn: %v", err)
	}
	var resolution string
	if err := store.QueryRowContext(ctx, `SELECT resolution FROM turn_interruptions WHERE turn_id = ?`, turnID).Scan(&resolution); err != nil {
		t.Fatalf("query resolution: %v", err)
	}
	if resolution != InterruptedResolutionClosed {
		t.Fatalf("resolution = %q, want %q", resolution, InterruptedResolutionClosed)
	}
}

// TestSessionWriterFence_BlocksStaleWriterOnStoreAssistantReply verifies KOP-296:
// a stale run cannot persist an assistant reply once a newer run owns the session.
func TestSessionWriterFence_BlocksStaleWriterOnStoreAssistantReply(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	repo := NewSessionRepository(store)

	sid := NewID()
	if err := repo.CreateSession(ctx, sid, "duncan", "telegram:1"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	runA := "turn-stale-A"
	runB := "turn-active-B"
	if err := store.ClaimSessionWriter(ctx, sid, runA); err != nil {
		t.Fatalf("ClaimSessionWriter(A): %v", err)
	}
	if err := store.ClaimSessionWriter(ctx, sid, runB); err != nil {
		t.Fatalf("ClaimSessionWriter(B): %v", err)
	}

	// Stale run A must be refused and write nothing.
	err := repo.StoreAssistantReply(core.WithTurnID(ctx, runA), NewID(), sid, "stale answer", "", "")
	if !errors.Is(err, ErrStaleSessionWriter) {
		t.Fatalf("stale StoreAssistantReply err = %v, want ErrStaleSessionWriter", err)
	}

	var count int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM session_messages WHERE session_id = ? AND role = 'assistant'`, sid).Scan(&count); err != nil {
		t.Fatalf("count assistant messages: %v", err)
	}
	if count != 0 {
		t.Fatalf("stale writer persisted %d assistant message(s), want 0", count)
	}

	// Active run B must succeed.
	if err := repo.StoreAssistantReply(core.WithTurnID(ctx, runB), NewID(), sid, "fresh answer", "", ""); err != nil {
		t.Fatalf("active StoreAssistantReply failed: %v", err)
	}
	var got string
	if err := store.QueryRowContext(ctx, `SELECT content FROM session_messages WHERE session_id = ? AND role = 'assistant'`, sid).Scan(&got); err != nil {
		t.Fatalf("query assistant message: %v", err)
	}
	if !strings.Contains(got, "fresh answer") {
		t.Fatalf("stored reply = %q, want fresh answer", got)
	}
}
