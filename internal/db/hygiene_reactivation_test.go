package db

import (
	"context"
	"testing"
)

// These tests encode the intent of the recall-index rebuild (RCA CC-3): an ACTIVE memory MUST
// be recallable — its FTS row must exist — even after a prune->reactivate cycle that healed only
// the base memory_state; and an INACTIVE memory must NOT be indexed.

func countSemFTS(t *testing.T, store *Store, sourceID string) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM memory_fts WHERE source_table='semantic_memory' AND source_id=?`, sourceID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRepairReactivatedMemoryDerivedRows_RebuildsActiveDarkFTS(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-active', 'fact', 'capital_japan', 'The capital of Japan is Tokyo.', 0.9, 'active'),
		        ('sem-pruned', 'fact', 'old_fact',       'a stale pruned fact',            0.1, 'pruned')`); err != nil {
		t.Fatal(err)
	}
	// Simulate the dark state: hygiene deleted the FTS rows on inactivation, reactivation healed
	// only base state.
	if _, err := store.ExecContext(ctx, `DELETE FROM memory_fts WHERE source_table='semantic_memory'`); err != nil {
		t.Fatal(err)
	}
	if got := countSemFTS(t, store, "sem-active"); got != 0 {
		t.Fatalf("precondition: sem-active should be dark, got %d fts rows", got)
	}

	rebuilt, err := store.repairReactivatedMemoryDerivedRows(ctx)
	if err != nil {
		t.Fatalf("repairReactivatedMemoryDerivedRows: %v", err)
	}
	if rebuilt != 1 {
		t.Errorf("rebuilt %d fts rows, want 1 (only the active dark row)", rebuilt)
	}

	// Active row is recallable again, with content/category matching the trigger exactly.
	var content, category string
	if err := store.QueryRowContext(ctx,
		`SELECT content, category FROM memory_fts WHERE source_table='semantic_memory' AND source_id='sem-active'`).
		Scan(&content, &category); err != nil {
		t.Fatalf("active row must be rebuilt into FTS: %v", err)
	}
	if content != "The capital of Japan is Tokyo." || category != "fact" {
		t.Errorf("rebuilt FTS = %q/%q, want value/category parity with the trigger", content, category)
	}
	// The pruned row must NOT be rebuilt (the pass gates on active).
	if got := countSemFTS(t, store, "sem-pruned"); got != 0 {
		t.Errorf("pruned row must not be rebuilt into FTS, got %d rows", got)
	}

	// Idempotent: a second pass adds nothing (NOT EXISTS guard).
	again, err := store.repairReactivatedMemoryDerivedRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Errorf("second pass rebuilt %d rows, want 0 (idempotent)", again)
	}
}

func TestMigration085RebuildsReactivatedMemoryFTS(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('m085-active', 'fact', 'k1', 'active fact value', 0.9, 'active'),
		        ('m085-pruned', 'fact', 'k2', 'pruned fact value', 0.1, 'pruned')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `DELETE FROM memory_fts WHERE source_table='semantic_memory'`); err != nil {
		t.Fatal(err)
	}

	// Rewind schema_version below 085 and re-run migrations (the upgraded-DB path).
	rewind := func() {
		if _, err := store.writeDB.Exec("DELETE FROM schema_version"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.writeDB.Exec("INSERT INTO schema_version (version) VALUES (84)"); err != nil {
			t.Fatal(err)
		}
		if err := store.runMigrations(); err != nil {
			t.Fatalf("runMigrations: %v", err)
		}
	}
	rewind()

	if got := countSemFTS(t, store, "m085-active"); got != 1 {
		t.Errorf("migration 085 must rebuild FTS for the active dark row, got %d", got)
	}
	if got := countSemFTS(t, store, "m085-pruned"); got != 0 {
		t.Errorf("migration 085 must NOT rebuild FTS for a pruned row, got %d", got)
	}

	// Idempotent on re-run (NOT IN guard).
	rewind()
	if got := countSemFTS(t, store, "m085-active"); got != 1 {
		t.Errorf("migration 085 must be idempotent, got %d fts rows for the active row", got)
	}
}
