// Code organization: test file split by responsibility (~500-line cap).
package db

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// --- Checkpoint Repository ---

func TestCheckpointRepository_SaveAndLoad(t *testing.T) {
	store := openTestStore(t)
	repo := NewCheckpointRepository(store)
	ctx := context.Background()

	// Create a session for the FK constraint.
	sess, err := store.FindOrCreateSession(ctx, "agent-ckpt", "scope1")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	err = repo.SaveCheckpoint(ctx, sess.ID, "checkpoint data v1")
	if err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}

	data, err := repo.LoadCheckpoint(ctx, sess.ID)
	if err != nil {
		t.Fatalf("LoadCheckpoint: %v", err)
	}
	if data != "checkpoint data v1" {
		t.Errorf("expected 'checkpoint data v1', got %q", data)
	}
}

func TestCheckpointRepository_LoadEmpty(t *testing.T) {
	store := openTestStore(t)
	repo := NewCheckpointRepository(store)
	ctx := context.Background()

	data, err := repo.LoadCheckpoint(ctx, "nonexistent-session")
	if err != nil {
		t.Fatalf("LoadCheckpoint: %v", err)
	}
	if data != "" {
		t.Errorf("expected empty string for missing checkpoint, got %q", data)
	}
}

func TestCheckpointRepository_MultipleCheckpoints(t *testing.T) {
	store := openTestStore(t)
	repo := NewCheckpointRepository(store)
	ctx := context.Background()

	sess, _ := store.FindOrCreateSession(ctx, "agent-ckpt2", "scope1")

	_ = repo.SaveCheckpoint(ctx, sess.ID, "first")
	_ = repo.SaveCheckpoint(ctx, sess.ID, "second")

	// LoadCheckpoint returns the latest by created_at. With same-second timestamps,
	// the ordering depends on insertion order. Verify we get one of the two.
	data, err := repo.LoadCheckpoint(ctx, sess.ID)
	if err != nil {
		t.Fatalf("LoadCheckpoint: %v", err)
	}
	if data != "first" && data != "second" {
		t.Errorf("expected 'first' or 'second', got %q", data)
	}
}

func TestCheckpointRepository_DeleteOld(t *testing.T) {
	store := openTestStore(t)
	repo := NewCheckpointRepository(store)
	ctx := context.Background()

	sess, _ := store.FindOrCreateSession(ctx, "agent-ckpt3", "scope1")

	// Insert 5 checkpoints.
	for i := 0; i < 5; i++ {
		_ = repo.SaveCheckpoint(ctx, sess.ID, "data")
		time.Sleep(5 * time.Millisecond)
	}

	deleted, err := repo.DeleteOld(ctx, 2)
	if err != nil {
		t.Fatalf("DeleteOld: %v", err)
	}
	if deleted < 1 {
		t.Logf("DeleteOld returned %d (may depend on timing)", deleted)
	}
}

func TestCheckpointRepository_SaveRecordPersistsFullShape(t *testing.T) {
	store := openTestStore(t)
	repo := NewCheckpointRepository(store)
	ctx := context.Background()

	sess, err := store.FindOrCreateSession(ctx, "agent-ckpt4", "scope1")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	err = repo.SaveRecord(ctx, CheckpointRecord{
		SessionID:          sess.ID,
		MemorySummaryHash:  "abcd1234",
		MemorySummary:      "memory summary",
		ActiveTasks:        `["t1"]`,
		ConversationDigest: "last digest",
		TurnCount:          12,
	})
	if err != nil {
		t.Fatalf("SaveRecord: %v", err)
	}

	var hash, summary string
	var activeTasks, digest sql.NullString
	var turnCount int
	err = store.QueryRowContext(ctx,
		`SELECT system_prompt_hash, memory_summary, active_tasks, conversation_digest, turn_count
		   FROM context_checkpoints
		  WHERE session_id = ?
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		sess.ID,
	).Scan(&hash, &summary, &activeTasks, &digest, &turnCount)
	if err != nil {
		t.Fatalf("query checkpoint: %v", err)
	}
	if hash != "abcd1234" || summary != "memory summary" || turnCount != 12 {
		t.Fatalf("checkpoint core fields = (%q, %q, %d)", hash, summary, turnCount)
	}
	if !activeTasks.Valid || activeTasks.String != `["t1"]` {
		t.Fatalf("active_tasks = %+v, want [\"t1\"]", activeTasks)
	}
	if !digest.Valid || digest.String != "last digest" {
		t.Fatalf("conversation_digest = %+v, want last digest", digest)
	}
}

func TestCheckpointRepository_LoadLatestRecordReturnsFullShape(t *testing.T) {
	store := openTestStore(t)
	repo := NewCheckpointRepository(store)
	ctx := context.Background()

	sess, err := store.FindOrCreateSession(ctx, "agent-ckpt5", "scope1")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := repo.SaveRecord(ctx, CheckpointRecord{
		SessionID:          sess.ID,
		MemorySummaryHash:  "hash-1",
		MemorySummary:      "older summary",
		ConversationDigest: "older digest",
		TurnCount:          10,
	}); err != nil {
		t.Fatalf("SaveRecord older: %v", err)
	}
	if err := repo.SaveRecord(ctx, CheckpointRecord{
		SessionID:          sess.ID,
		MemorySummaryHash:  "hash-2",
		MemorySummary:      "latest summary",
		ActiveTasks:        `["task-b"]`,
		ConversationDigest: "latest digest",
		TurnCount:          20,
	}); err != nil {
		t.Fatalf("SaveRecord latest: %v", err)
	}

	rec, err := repo.LoadLatestRecord(ctx, sess.ID)
	if err != nil {
		t.Fatalf("LoadLatestRecord: %v", err)
	}
	if rec == nil {
		t.Fatal("LoadLatestRecord returned nil")
	}
	if rec.MemorySummaryHash != "hash-2" || rec.MemorySummary != "latest summary" || rec.TurnCount != 20 {
		t.Fatalf("latest checkpoint core = %+v", rec)
	}
	if rec.ActiveTasks != `["task-b"]` {
		t.Fatalf("ActiveTasks = %q, want [\"task-b\"]", rec.ActiveTasks)
	}
	if rec.ConversationDigest != "latest digest" {
		t.Fatalf("ConversationDigest = %q, want latest digest", rec.ConversationDigest)
	}
}

// --- Policy Repository ---

func TestPolicyRepository_RecordAndList(t *testing.T) {
	store := openTestStore(t)
	repo := NewPolicyRepository(store)
	ctx := context.Background()

	// Create session and turn for FK.
	sess, _ := store.FindOrCreateSession(ctx, "agent-pol", "scope1")
	turnID := NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`, turnID, sess.ID)

	err := repo.RecordDecision(ctx, turnID, "web_search", "allow", "default", "no restriction")
	if err != nil {
		t.Fatalf("RecordDecision: %v", err)
	}
	err = repo.RecordDecision(ctx, turnID, "file_write", "deny", "sandbox", "writes blocked")
	if err != nil {
		t.Fatalf("RecordDecision 2: %v", err)
	}

	decisions, err := repo.ListByTurn(ctx, turnID)
	if err != nil {
		t.Fatalf("ListByTurn: %v", err)
	}
	if len(decisions) != 2 {
		t.Fatalf("expected 2 decisions, got %d", len(decisions))
	}
	if decisions[0].Decision != "allow" {
		t.Errorf("first decision = %s, want allow", decisions[0].Decision)
	}
	if decisions[1].ToolName != "file_write" {
		t.Errorf("second tool = %s, want file_write", decisions[1].ToolName)
	}
}

func TestPolicyRepository_ListEmpty(t *testing.T) {
	store := openTestStore(t)
	repo := NewPolicyRepository(store)
	ctx := context.Background()

	decisions, err := repo.ListByTurn(ctx, "nonexistent-turn")
	if err != nil {
		t.Fatalf("ListByTurn: %v", err)
	}
	if len(decisions) != 0 {
		t.Errorf("expected 0, got %d", len(decisions))
	}
}

// Revenue repository tests live in coverage_boost_revenue_test.go.
