package db

import (
	"context"
	"testing"
)

func TestMemoryRepository_WorkingMemory(t *testing.T) {
	store := testTempStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	if err := repo.StoreWorking(ctx, "w-1", "sess-1", "goal", "finish the task"); err != nil {
		t.Fatalf("StoreWorking: %v", err)
	}
	if err := repo.StoreWorking(ctx, "w-2", "sess-1", "note", "remember to check cache"); err != nil {
		t.Fatalf("StoreWorking second: %v", err)
	}

	rows, err := repo.QueryWorkingBySession(ctx, "sess-1", 10)
	if err != nil {
		t.Fatalf("QueryWorkingBySession: %v", err)
	}
	if len(rows) != 2 {
		t.Errorf("got %d rows, want 2", len(rows))
	}
	if rows[0].Tier != "working" {
		t.Errorf("Tier = %q, want working", rows[0].Tier)
	}

	// Delete one and verify count.
	if err := repo.DeleteWorking(ctx, "w-1"); err != nil {
		t.Fatalf("DeleteWorking: %v", err)
	}
	rows, err = repo.QueryWorkingBySession(ctx, "sess-1", 10)
	if err != nil {
		t.Fatalf("QueryWorkingBySession after delete: %v", err)
	}
	if len(rows) != 1 {
		t.Errorf("got %d rows after delete, want 1", len(rows))
	}
}

func TestMemoryRepository_SemanticMemory(t *testing.T) {
	store := testTempStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	if err := repo.StoreSemantic(ctx, "s-1", "user", "name", "Alice", 0.95); err != nil {
		t.Fatalf("StoreSemantic: %v", err)
	}
	if err := repo.StoreSemantic(ctx, "s-2", "user", "role", "admin", 0.90); err != nil {
		t.Fatalf("StoreSemantic second: %v", err)
	}

	rows, err := repo.QuerySemantic(ctx, "user", 10)
	if err != nil {
		t.Fatalf("QuerySemantic: %v", err)
	}
	if len(rows) != 2 {
		t.Errorf("got %d rows, want 2", len(rows))
	}

	// Upsert — confidence should update.
	if err := repo.StoreSemantic(ctx, "s-1b", "user", "name", "Bob", 0.99); err != nil {
		t.Fatalf("StoreSemantic upsert: %v", err)
	}
	got, err := repo.GetSemantic(ctx, "user", "name")
	if err != nil {
		t.Fatalf("GetSemantic: %v", err)
	}
	if got == nil {
		t.Fatal("GetSemantic returned nil")
	}
	if got.Value != "Bob" {
		t.Errorf("Value = %q, want Bob", got.Value)
	}
	if got.Confidence != 0.99 {
		t.Errorf("Confidence = %f, want 0.99", got.Confidence)
	}
}

func TestMemoryRepository_EpisodicMemory(t *testing.T) {
	store := testTempStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	if err := repo.StoreEpisodic(ctx, "e-1", "task", "completed login flow", 8); err != nil {
		t.Fatalf("StoreEpisodic: %v", err)
	}
	if err := repo.StoreEpisodic(ctx, "e-2", "error", "rate limit hit", 3); err != nil {
		t.Fatalf("StoreEpisodic second: %v", err)
	}

	rows, err := repo.QueryEpisodic(ctx, 10)
	if err != nil {
		t.Fatalf("QueryEpisodic: %v", err)
	}
	if len(rows) != 2 {
		t.Errorf("got %d rows, want 2", len(rows))
	}
	// First result should be highest importance.
	if rows[0].Importance != 8 {
		t.Errorf("first importance = %f, want 8", rows[0].Importance)
	}
}

func TestMemoryRepository_SemanticUpsertResetsState(t *testing.T) {
	store := testTempStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	// Create a semantic entry.
	if err := repo.StoreSemantic(ctx, "s-state-1", "prefs", "theme", "dark", 0.9); err != nil {
		t.Fatalf("StoreSemantic: %v", err)
	}

	// Manually mark it as superseded with a reason.
	_, err := store.ExecContext(ctx,
		`UPDATE semantic_memory SET memory_state = 'superseded', state_reason = 'outdated' WHERE category = 'prefs' AND key = 'theme'`)
	if err != nil {
		t.Fatalf("manual state update: %v", err)
	}

	// Verify state was set.
	var state, reason string
	err = store.QueryRowContext(ctx,
		`SELECT memory_state, COALESCE(state_reason, '') FROM semantic_memory WHERE category = 'prefs' AND key = 'theme'`).Scan(&state, &reason)
	if err != nil {
		t.Fatalf("verify pre-condition: %v", err)
	}
	if state != "superseded" {
		t.Fatalf("pre-condition: state = %q, want superseded", state)
	}

	// Upsert the same key — should reset state to active and clear reason.
	if err := repo.StoreSemantic(ctx, "s-state-2", "prefs", "theme", "light", 0.95); err != nil {
		t.Fatalf("StoreSemantic upsert: %v", err)
	}

	err = store.QueryRowContext(ctx,
		`SELECT memory_state, COALESCE(state_reason, '') FROM semantic_memory WHERE category = 'prefs' AND key = 'theme'`).Scan(&state, &reason)
	if err != nil {
		t.Fatalf("verify post-upsert: %v", err)
	}
	if state != "active" {
		t.Errorf("memory_state = %q after upsert, want 'active'", state)
	}
	if reason != "" {
		t.Errorf("state_reason = %q after upsert, want empty", reason)
	}
}

func TestMemoryRepository_GetSemantic_NotFound(t *testing.T) {
	store := testTempStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	got, err := repo.GetSemantic(ctx, "nonexistent", "key")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Error("expected nil for missing semantic key")
	}
}

// TestStoreKnowledgeFact_RejectsFragmentSubject guards the recurring-source #3
// write gate: the shared distilled-relation writer must refuse a subject that
// opens with a prose-fragment word (the garbage-triple signature) while still
// accepting a legitimate multi-word lowercase concept subject. This keeps the
// gate aligned with the per-document extractor's strong garbage signal without
// regressing legitimate distilled facts.
func TestStoreKnowledgeFact_RejectsFragmentSubject(t *testing.T) {
	store := testTempStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	// Garbage: prose-fragment opener — must be rejected.
	if err := repo.StoreKnowledgeFact(ctx, NewID(),
		"To design a memory-bounded LRU", "uses", "two data structures",
		"semantic_memory", "src-1", 0.75); err == nil {
		t.Fatal("expected fragment-opener subject to be rejected, got nil error")
	}
	// Empty subject — must be rejected.
	if err := repo.StoreKnowledgeFact(ctx, NewID(),
		"   ", "uses", "x", "semantic_memory", "src-2", 0.75); err == nil {
		t.Fatal("expected empty subject to be rejected, got nil error")
	}
	// Legitimate distilled concept subject (lowercase, multi-word) — must pass.
	if err := repo.StoreKnowledgeFact(ctx, NewID(),
		"rollout controller", "depends_on", "deployment health",
		"episode_distillation", "src-3", 0.8); err != nil {
		t.Fatalf("legitimate concept subject was wrongly rejected: %v", err)
	}
	var n int
	if err := store.QueryRowContext(ctx,
		`SELECT count(*) FROM knowledge_facts WHERE subject = 'rollout controller'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("legitimate fact not persisted: got %d rows, want 1", n)
	}
}

// TestMarkContacted_ReinforcesSemanticConfidence: recalling a durable (semantic)
// memory must raise its confidence, so usefulness keeps it above the 0.15 prune line
// (reverses the exclude->decay->prune starvation). Episodic contact only resets the
// clock (no confidence column in its prune).
func TestMarkContacted_ReinforcesSemanticConfidence(t *testing.T) {
	store := testTempStore(t)
	repo := NewMemoryRepository(store)
	ctx := context.Background()

	_, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-r', 'k', 'key', 'a durable fact', 0.5, 'active')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkContacted(ctx, "semantic_memory", []string{"sem-r"}); err != nil {
		t.Fatalf("MarkContacted: %v", err)
	}

	var conf float64
	if err := store.QueryRowContext(ctx,
		`SELECT confidence FROM semantic_memory WHERE id = 'sem-r'`).Scan(&conf); err != nil {
		t.Fatalf("query: %v", err)
	}
	if conf <= 0.5 {
		t.Fatalf("recall must reinforce durable confidence (0.5 + %g); got %.3f", RecallReinforcement, conf)
	}
}
