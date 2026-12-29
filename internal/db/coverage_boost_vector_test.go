// Code organization: test file split by responsibility (~500-line cap).
package db

import (
	"context"
	"testing"
)

// --- Store methods: Stats, Ping, TruncateAllData ---

func TestStore_Stats(t *testing.T) {
	store := openTestStore(t)
	// Stats reports the writer pool, pinned to a single serialized connection for
	// file-backed databases (read concurrency lives on the separate read pool).
	stats := store.Stats()
	if stats.MaxOpenConnections != 1 {
		t.Errorf("writer-pool MaxOpenConnections = %d, want 1", stats.MaxOpenConnections)
	}
}

func TestStore_Ping(t *testing.T) {
	store := openTestStore(t)
	if err := store.Ping(); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestStore_TruncateAllData(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Insert some data.
	sess, _ := store.FindOrCreateSession(ctx, "agent-trunc", "scope1")
	_, _ = store.InsertMessage(ctx, sess.ID, "user", "hello")

	// Truncate.
	err := store.TruncateAllData()
	if err != nil {
		t.Fatalf("TruncateAllData: %v", err)
	}

	// Verify sessions are cleared.
	var count int
	_ = store.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions").Scan(&count)
	if count != 0 {
		t.Errorf("sessions count = %d after truncate, want 0", count)
	}

	_ = store.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_messages").Scan(&count)
	if count != 0 {
		t.Errorf("session_messages count = %d after truncate, want 0", count)
	}
}

func TestSessionRepository_SetNickname_Verify(t *testing.T) {
	store := openTestStore(t)
	sessRepo := NewSessionRepository(store)
	ctx := context.Background()

	sess, _ := store.FindOrCreateSession(ctx, "agent-nick", "scope1")
	err := sessRepo.SetNickname(ctx, sess.ID, "My Session")
	if err != nil {
		t.Fatalf("SetNickname: %v", err)
	}

	got, err := store.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if !got.Nickname.Valid || got.Nickname.String != "My Session" {
		t.Errorf("nickname = %v, want 'My Session'", got.Nickname)
	}
}

func TestSessionRepository_FindActiveSession_Coverage(t *testing.T) {
	store := openTestStore(t)
	sessRepo := NewSessionRepository(store)
	ctx := context.Background()

	_ = sessRepo.CreateSession(ctx, "sess-find-1", "agent-find", "scope-find")

	id, err := sessRepo.FindActiveSession(ctx, "agent-find", "scope-find")
	if err != nil {
		t.Fatalf("FindActiveSession: %v", err)
	}
	if id != "sess-find-1" {
		t.Errorf("id = %s, want sess-find-1", id)
	}

	// Nonexistent returns empty string.
	id, err = sessRepo.FindActiveSession(ctx, "no-agent", "no-scope")
	if err != nil {
		t.Fatalf("FindActiveSession nonexistent: %v", err)
	}
	if id != "" {
		t.Errorf("expected empty string, got %s", id)
	}
}

// --- Hippocampus: SyncBuiltinTables ---

func TestHippocampusRegistry_SyncBuiltinTables(t *testing.T) {
	store := openTestStore(t)
	hippo := NewHippocampusRegistry(store)
	ctx := context.Background()

	err := hippo.SyncBuiltinTables(ctx)
	if err != nil {
		t.Fatalf("SyncBuiltinTables: %v", err)
	}

	tables, err := hippo.ListAllTables(ctx)
	if err != nil {
		t.Fatalf("ListAllTables: %v", err)
	}
	if len(tables) < 10 {
		t.Errorf("expected >= 10 builtin tables, got %d", len(tables))
	}

	// Verify a known table exists.
	found := false
	for _, tbl := range tables {
		if tbl.TableName == "sessions" {
			found = true
			break
		}
	}
	if !found {
		t.Error("sessions table should be registered")
	}
}

// --- nullString helper ---

func TestNullString(t *testing.T) {
	ns := nullString("")
	if ns.Valid {
		t.Error("empty string should be invalid")
	}

	ns = nullString("hello")
	if !ns.Valid || ns.String != "hello" {
		t.Errorf("expected valid 'hello', got %v", ns)
	}
}
