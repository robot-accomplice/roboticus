package db

import (
	"context"
	"testing"
)

func tempStore(t *testing.T) *Store {
	t.Helper()
	return openTestStore(t)
}

func TestSessionRepository_CreateAndFind(t *testing.T) {
	store := tempStore(t)
	repo := NewSessionRepository(store)
	ctx := context.Background()

	id := NewID()
	if err := repo.CreateSession(ctx, id, "agent1", "api"); err != nil {
		t.Fatal(err)
	}

	found, err := repo.FindActiveSession(ctx, "agent1", "api")
	if err != nil {
		t.Fatal(err)
	}
	if found != id {
		t.Errorf("found = %q, want %q", found, id)
	}
}

func TestSessionRepository_FindNonexistent(t *testing.T) {
	store := tempStore(t)
	repo := NewSessionRepository(store)
	ctx := context.Background()

	found, err := repo.FindActiveSession(ctx, "nobody", "nowhere")
	if err != nil {
		t.Fatal(err)
	}
	if found != "" {
		t.Errorf("expected empty, got %q", found)
	}
}

func TestSessionRepository_SetNickname(t *testing.T) {
	store := tempStore(t)
	repo := NewSessionRepository(store)
	ctx := context.Background()

	id := NewID()
	_ = repo.CreateSession(ctx, id, "agent1", "api")
	if err := repo.SetNickname(ctx, id, "Test Chat"); err != nil {
		t.Fatal(err)
	}

	var nickname *string
	_ = store.QueryRowContext(ctx, `SELECT nickname FROM sessions WHERE id = ?`, id).Scan(&nickname)
	if nickname == nil || *nickname != "Test Chat" {
		t.Errorf("nickname = %v, want 'Test Chat'", nickname)
	}
}

func TestHippocampusRegistry_SyncAndList(t *testing.T) {
	store := tempStore(t)
	hippo := NewHippocampusRegistry(store)
	ctx := context.Background()

	if err := hippo.SyncBuiltinTables(ctx); err != nil {
		t.Fatal(err)
	}

	tables, err := hippo.ListAllTables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) < 10 {
		t.Errorf("expected >= 10 tables, got %d", len(tables))
	}

	// Check a specific table.
	found := false
	for _, tbl := range tables {
		if tbl.TableName == "sessions" {
			found = true
			if tbl.Description == "" {
				t.Error("sessions description should not be empty")
			}
			break
		}
	}
	if !found {
		t.Error("sessions table not found in hippocampus")
	}
}

func TestHippocampusRegistry_RegisterCustomTable(t *testing.T) {
	store := tempStore(t)
	hippo := NewHippocampusRegistry(store)
	ctx := context.Background()

	err := hippo.RegisterTable(ctx, "custom_data", "Agent-created data store", `["id","value","created_at"]`)
	if err != nil {
		t.Fatal(err)
	}

	tables, _ := hippo.ListAllTables(ctx)
	found := false
	for _, tbl := range tables {
		if tbl.TableName == "custom_data" {
			found = true
			if tbl.Description != "Agent-created data store" {
				t.Errorf("description = %q", tbl.Description)
			}
		}
	}
	if !found {
		t.Error("custom table not registered")
	}

	// Update should work (upsert).
	_ = hippo.RegisterTable(ctx, "custom_data", "Updated description", `["id","value","updated_at"]`)
	tables, _ = hippo.ListAllTables(ctx)
	for _, tbl := range tables {
		if tbl.TableName == "custom_data" && tbl.Description != "Updated description" {
			t.Error("upsert did not update description")
		}
	}
}

// TestSessionRepository_DeleteSessionCascade guards the transactional cascade
// fix (code-audit M3): DeleteSession must remove all dependent rows and
// surface errors, not silently orphan children under a deleted parent.
func TestSessionRepository_DeleteSessionCascade(t *testing.T) {
	store := tempStore(t)
	repo := NewSessionRepository(store)
	ctx := context.Background()

	id := NewID()
	if err := repo.CreateSession(ctx, id, "agent1", "api"); err != nil {
		t.Fatal(err)
	}
	if err := repo.StoreMessage(ctx, NewID(), id, "user", "hello"); err != nil {
		t.Fatal(err)
	}
	// Insert a turn + grandchild tool_call directly to exercise the loop.
	turnID := NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, turnID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status) VALUES (?, ?, ?, ?, ?)`, NewID(), turnID, "noop", "{}", "success"); err != nil {
		t.Fatal(err)
	}

	if err := repo.DeleteSession(ctx, id); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	for _, q := range []struct {
		table string
		sql   string
	}{
		{"sessions", `SELECT count(*) FROM sessions WHERE id = ?`},
		{"session_messages", `SELECT count(*) FROM session_messages WHERE session_id = ?`},
		{"turns", `SELECT count(*) FROM turns WHERE session_id = ?`},
	} {
		var n int
		if err := store.QueryRowContext(ctx, q.sql, id).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", q.table, err)
		}
		if n != 0 {
			t.Errorf("%s not cascade-deleted: %d rows remain", q.table, n)
		}
	}
	var toolCalls int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FROM tool_calls WHERE turn_id = ?`, turnID).Scan(&toolCalls); err != nil {
		t.Fatal(err)
	}
	if toolCalls != 0 {
		t.Errorf("grandchild tool_calls orphaned: %d rows remain", toolCalls)
	}
}
