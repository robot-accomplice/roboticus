package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/db"
)

// sessions.updated_at was historically written only at create/archive, so ListSessions
// (ORDER BY updated_at DESC) never reflected real use and the DB quiescence check went
// permanently stale. persistAssistantMessage must now stamp it on each reply.
func TestPersistAssistantMessage_BumpsSessionUpdatedAt(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/sess.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	const sid = "s1"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'k', 'active', datetime('now','-1 hour'), datetime('now','-1 hour'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	var before string
	if err := store.QueryRowContext(ctx, `SELECT updated_at FROM sessions WHERE id = ?`, sid).Scan(&before); err != nil {
		t.Fatalf("read before: %v", err)
	}

	p := &Pipeline{store: store}
	sess := NewSession(sid, "a", "agent")
	if _, err := p.persistAssistantMessage(ctx, sess, "here is the answer", ""); err != nil {
		t.Fatalf("persistAssistantMessage: %v", err)
	}

	var after string
	if err := store.QueryRowContext(ctx, `SELECT updated_at FROM sessions WHERE id = ?`, sid).Scan(&after); err != nil {
		t.Fatalf("read after: %v", err)
	}
	if after == before {
		t.Errorf("persistAssistantMessage must bump sessions.updated_at (before=%q, after=%q)", before, after)
	}
}
