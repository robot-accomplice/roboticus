package pipeline

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/core"
)

// KOP-435. Stage 5 stores the operator message and opens its turn in one
// transaction. Before, a failed turn INSERT was only logged and the turn went on,
// so history held a user message that no turn owns. The turn must now fail loud
// and leave no message behind.
func TestStageMessageStorage_TurnFailureFailsTurnAndLeavesNoMessage(t *testing.T) {
	p, pc := newBotCommandFixture(t)
	pc.isBotCommand = false
	pc.input.Content = "hello"
	ctx := context.Background()
	if _, err := p.store.ExecContext(ctx,
		`CREATE TRIGGER fail_turn BEFORE INSERT ON turns BEGIN SELECT RAISE(ABORT, 'turn insert refused'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	err := p.stageMessageStorage(ctx, pc)
	if !errors.Is(err, core.ErrDatabase) {
		t.Fatalf("stageMessageStorage err = %v, want ErrDatabase: a turn without its row must not run", err)
	}
	var n int
	if err := p.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM session_messages WHERE session_id = ?`, pc.session.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("session_messages rows = %d after a failed turn insert, want 0", n)
	}
}

func TestStageMessageStorage_OpensTurnWithMessage(t *testing.T) {
	p, pc := newBotCommandFixture(t)
	pc.isBotCommand = false
	pc.input.Content = "hello"
	pc.input.TurnID = "turn-kop435"
	ctx := context.Background()

	if err := p.stageMessageStorage(ctx, pc); err != nil {
		t.Fatalf("stageMessageStorage: %v", err)
	}
	if pc.turnID != "turn-kop435" {
		t.Fatalf("pc.turnID = %q, want the caller's turn id", pc.turnID)
	}
	var n int
	if err := p.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM turns WHERE id = 'turn-kop435' AND session_id = ?`, pc.session.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("turn rows = %d, want 1", n)
	}
}
