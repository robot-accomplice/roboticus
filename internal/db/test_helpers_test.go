package db

import (
	"context"
	"testing"
)

func testTempStore(t *testing.T) *Store {
	t.Helper()
	return openTestStore(t)
}

// seedTurnForTrace creates the parent session+turn rows needed for FK constraints.
func seedTurnForTrace(t *testing.T, store *Store, sessionID, turnID string) {
	t.Helper()
	ctx := context.Background()
	_, _ = store.ExecContext(ctx, `INSERT OR IGNORE INTO sessions (id, agent_id, scope_key) VALUES (?, 'test-agent', 'test')`, sessionID)
	_, err := store.ExecContext(ctx, `INSERT OR IGNORE INTO turns (id, session_id) VALUES (?, ?)`, turnID, sessionID)
	if err != nil {
		t.Fatalf("seedTurnForTrace: %v", err)
	}
}
