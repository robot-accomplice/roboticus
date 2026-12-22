package db

import (
	"context"
	"testing"
)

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
