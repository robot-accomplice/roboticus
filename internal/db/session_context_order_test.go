// KOP-434: session_messages.created_at holds INTEGER epoch ms since migration 199.
// ORDER BY datetime(created_at) feeds those milliseconds to a function that expects a text
// timestamp or a Julian day, so it yields NULL for every row. Every row then ties and the
// ordering falls back to rowid, which is insertion order. A session whose messages were written
// out of chronological order is rebuilt in the wrong order, and the model reads a jumbled history.
package db

import (
	"context"
	"testing"
)

func TestLoadRecentContextMessages_OrdersByTimeNotInsertion(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if err := NewSessionRepository(store).CreateSession(ctx, "sess-order-1", "agent-1", "scope-1"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Insert so that rowid order and chronological order disagree.
	seed := []struct {
		id        string
		content   string
		createdAt int64
	}{
		{"m-third", "third", 3000},
		{"m-first", "first", 1000},
		{"m-second", "second", 2000},
	}
	for _, m := range seed {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', ?, ?)`,
			m.id, "sess-order-1", m.content, m.createdAt); err != nil {
			t.Fatalf("insert %s: %v", m.id, err)
		}
	}

	rows, err := store.LoadRecentContextMessages(ctx, "sess-order-1")
	if err != nil {
		t.Fatalf("LoadRecentContextMessages: %v", err)
	}
	want := []string{"first", "second", "third"}
	if len(rows) != len(want) {
		t.Fatalf("got %d messages, want %d", len(rows), len(want))
	}
	for i, w := range want {
		if rows[i].Content != w {
			t.Fatalf("message %d is %q, want %q; messages must come back oldest-first by created_at, not by insertion order", i, rows[i].Content, w)
		}
	}
}
