package memory

import (
	"context"
	"path/filepath"
	"testing"

	"kopos/internal/db"
)

// Curation deletes and rewrites memory rows and the whole search index. The quiescence gate is
// the only thing that keeps it off a live conversation, so it must see a session that was
// touched a moment ago. These tests guard that gate, not the SQL that implements it.
func TestIsQuiescent_LiveSessionBlocksCuration(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "quiescence.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	// Epoch ms, because that is what the engine writes (KOP-434).
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES ('live', 'agent', 'live', 'active',
		         CAST(unixepoch('subsec') * 1000 AS INTEGER),
		         CAST(unixepoch('subsec') * 1000 AS INTEGER))`); err != nil {
		t.Fatalf("insert live session: %v", err)
	}

	if isQuiescent(ctx, store) {
		t.Fatal("a session updated just now must block curation; curation rewrites memory under the live turn")
	}
}

func TestIsQuiescent_IdleSessionAllowsCuration(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "quiescence-idle.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES ('idle', 'agent', 'idle', 'active',
		         CAST(unixepoch('now', '-1 hour') AS INTEGER) * 1000,
		         CAST(unixepoch('now', '-1 hour') AS INTEGER) * 1000)`); err != nil {
		t.Fatalf("insert idle session: %v", err)
	}

	if !isQuiescent(ctx, store) {
		t.Fatal("an hour-old session must not block curation; curation would never run")
	}
}
