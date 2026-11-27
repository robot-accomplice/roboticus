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

// TestMemoryRepository_StoreRelationship pins the relationship-memory upsert.
func TestMemoryRepository_StoreRelationship(t *testing.T) {
	store := openTestStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	err := repo.StoreRelationship(ctx, "rel-1", "entity-alice", "Alice", 0.8)
	if err != nil {
		t.Fatalf("StoreRelationship: %v", err)
	}

	// Upsert same entity should update.
	err = repo.StoreRelationship(ctx, "rel-2", "entity-alice", "Alice B", 0.9)
	if err != nil {
		t.Fatalf("StoreRelationship upsert: %v", err)
	}

	var name string
	var trust float64
	_ = store.QueryRowContext(ctx, `SELECT entity_name, trust_score FROM relationship_memory WHERE entity_id = 'entity-alice'`).Scan(&name, &trust)
	if name != "Alice B" {
		t.Errorf("entity_name = %q, want 'Alice B'", name)
	}
	if trust != 0.9 {
		t.Errorf("trust_score = %f, want 0.9", trust)
	}
}

// --- Routing Dataset ---

func TestRoutingDatasetRepo_SaveAndList(t *testing.T) {
	store := openTestStore(t)
	repo := NewRoutingDatasetRepo(store)
	ctx := context.Background()

	// Create session + turn for FK.
	sess, _ := store.FindOrCreateSession(ctx, "agent-route", "scope1")
	turnID := NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`, turnID, sess.ID)

	err := repo.SaveRoutingExample(ctx, turnID, "gpt-4", 0.7, 0.6, "claude-3", true, `{"test":true}`)
	if err != nil {
		t.Fatalf("SaveRoutingExample: %v", err)
	}

	examples, err := repo.ListRoutingExamples(ctx, 10)
	if err != nil {
		t.Fatalf("ListRoutingExamples: %v", err)
	}
	if len(examples) != 1 {
		t.Fatalf("expected 1, got %d", len(examples))
	}
	if examples[0].ProductionModel != "gpt-4" {
		t.Errorf("production_model = %s, want gpt-4", examples[0].ProductionModel)
	}
	if !examples[0].Agreed {
		t.Error("agreed should be true")
	}
}

func TestRoutingDatasetRepo_ListDefaultLimit(t *testing.T) {
	store := openTestStore(t)
	repo := NewRoutingDatasetRepo(store)
	ctx := context.Background()

	// Passing 0 should use default limit of 50.
	examples, err := repo.ListRoutingExamples(ctx, 0)
	if err != nil {
		t.Fatalf("ListRoutingExamples default: %v", err)
	}
	if len(examples) != 0 {
		t.Errorf("expected 0 in empty db, got %d", len(examples))
	}
}

// --- Session Repository (repository.go) ---

func TestSessionRepository_LoadMessages(t *testing.T) {
	store := openTestStore(t)
	sessRepo := NewSessionRepository(store)
	ctx := context.Background()

	sess, _ := store.FindOrCreateSession(ctx, "agent-msg", "scope1")

	_ = sessRepo.StoreMessage(ctx, "msg-1", sess.ID, "user", "hello")
	_ = sessRepo.StoreMessage(ctx, "msg-2", sess.ID, "assistant", "hi there")

	msgs, err := sessRepo.LoadMessages(ctx, sess.ID, 10)
	if err != nil {
		t.Fatalf("LoadMessages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Errorf("first message role = %s, want 'user'", msgs[0].Role)
	}
}

func TestSessionRepository_RecordInferenceCost_Verify(t *testing.T) {
	store := openTestStore(t)
	sessRepo := NewSessionRepository(store)
	ctx := context.Background()

	err := sessRepo.RecordInferenceCost(ctx, "cost-1", "gpt-4", "openai", 100, 200, 0.05)
	if err != nil {
		t.Fatalf("RecordInferenceCost: %v", err)
	}

	var cost float64
	_ = store.QueryRowContext(ctx, `SELECT cost FROM inference_costs WHERE id = 'cost-1'`).Scan(&cost)
	if cost != 0.05 {
		t.Errorf("cost = %f, want 0.05", cost)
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

	tables, err := hippo.ListTables(ctx)
	if err != nil {
		t.Fatalf("ListTables: %v", err)
	}
	if len(tables) < 10 {
		t.Errorf("expected >= 10 builtin tables, got %d", len(tables))
	}

	// Verify a known table exists.
	found := false
	for _, tbl := range tables {
		if tbl.Name == "sessions" {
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
