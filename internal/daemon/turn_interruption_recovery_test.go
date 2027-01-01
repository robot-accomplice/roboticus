package daemon

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func TestDaemon_NotifyInterruptedTurnsOnRestart(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed an interrupted channel turn as recorded by pipeline.recordInterruption during shutdown.
	_, err := store.ExecContext(ctx,
		`INSERT INTO turn_interruptions
		   (id, turn_id, session_id, reason, stage, elapsed_ms,
		    tools_completed, tools_in_flight, side_effects_committed,
		    processes_reaped, reap_ok, quiesced, quiesce_ms,
		    channel, reply_recipient, input_content)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"int-1", "turn-restart-1", "sess-restart-1", "context canceled", "inference", 14000,
		0, 0, "", 0, 1, 1, 5,
		"telegram", "chat-42", "Book my flight to Lisbon tomorrow",
	)
	if err != nil {
		t.Fatalf("seed turn_interruptions: %v", err)
	}

	router := channel.NewRouter(channel.NewDeliveryQueue(nil))
	adapter := &terminalFailureAdapter{}
	router.Register(adapter)

	d := &Daemon{
		store:  store,
		router: router,
	}

	// Restart recovery must notify the user once.
	if n := d.notifyInterruptedTurns(ctx); n != 1 {
		t.Fatalf("first notifyInterruptedTurns = %d, want 1", n)
	}
	if len(adapter.sent) != 1 {
		t.Fatalf("sent notices = %d, want 1", len(adapter.sent))
	}
	got := adapter.sent[0]
	if got.RecipientID != "chat-42" {
		t.Errorf("RecipientID = %q, want chat-42", got.RecipientID)
	}
	if !strings.Contains(got.Content, "restarted") || !strings.Contains(got.Content, "Book my flight to Lisbon tomorrow") {
		t.Errorf("unexpected notice content: %q", got.Content)
	}

	// Second start / repeat call must be idempotent (no duplicate notice).
	if n := d.notifyInterruptedTurns(ctx); n != 0 {
		t.Fatalf("second notifyInterruptedTurns = %d, want 0", n)
	}
	if len(adapter.sent) != 1 {
		t.Fatalf("sent notices after replay = %d, want 1", len(adapter.sent))
	}
}

func TestFormatInterruptedTurnNotice_MentionsCommittedSideEffects(t *testing.T) {
	msg := formatInterruptedTurnNotice(db.InterruptedTurnRow{
		InputContent:         "send the invoice",
		SideEffectsCommitted: "send_email",
	})
	if !strings.Contains(msg, "send_email") || !strings.Contains(msg, "not replayed") {
		t.Fatalf("expected committed side effects + no-replay note in notice, got %q", msg)
	}
}

// TestDaemon_ForcedKillReconcilesAndNotifiesOnceWithoutReplayingTools simulates
// a SIGKILL mid-tool (turn left 'running' from a dead process, no prior
// turn_interruptions row) and verifies startup reconciliation + single notice (KOP-296).
func TestDaemon_ForcedKillReconcilesAndNotifiesOnceWithoutReplayingTools(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	repo := db.NewSessionRepository(store)
	sid := db.NewID()
	if err := repo.CreateSession(ctx, sid, "duncan", "telegram:chat-99"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turnID := db.NewID()
	if err := repo.CreateTurn(ctx, turnID, sid); err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	if err := store.MarkTurnRunning(ctx, turnID, sid, "pid-killed-9999", "telegram", "chat-99", "Email the client the Q4 deck"); err != nil {
		t.Fatalf("MarkTurnRunning: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status) VALUES (?, ?, 'send_email', '{}', 'sent ok', 'success')`,
		db.NewID(), turnID); err != nil {
		t.Fatalf("seed tool_call: %v", err)
	}

	router := channel.NewRouter(channel.NewDeliveryQueue(nil))
	adapter := &terminalFailureAdapter{}
	router.Register(adapter)

	d := &Daemon{store: store, router: router}
	if n := d.reconcileOrphanedRunningTurns(ctx); n != 1 {
		t.Fatalf("reconcileOrphanedRunningTurns = %d, want 1", n)
	}
	if n := d.notifyInterruptedTurns(ctx); n != 1 {
		t.Fatalf("notifyInterruptedTurns = %d, want 1", n)
	}
	if len(adapter.sent) != 1 {
		t.Fatalf("sent notices = %d, want 1", len(adapter.sent))
	}
	notice := adapter.sent[0].Content
	for _, want := range []string{"Email the client the Q4 deck", "send_email", "not replayed"} {
		if !strings.Contains(notice, want) {
			t.Errorf("notice missing %q: %q", want, notice)
		}
	}
}
