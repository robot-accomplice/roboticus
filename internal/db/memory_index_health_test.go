package db

import (
	"context"
	"testing"
)

// TestMemoryIndexHealth_CountsDarkActiveRows encodes the RCA CC-3 signal: an ACTIVE
// memory whose derived FTS row was deleted on a prune->reactivate cycle is DARK to
// recall, and the coverage probe must count it so a downstream empty retrieval is not
// mistaken for a truly empty corpus (the false "no memory" denial). It must count only
// active dark rows, never pruned ones.
func TestMemoryIndexHealth_CountsDarkActiveRows(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-a', 'fact', 'k1', 'active fact one', 0.9, 'active'),
		        ('sem-b', 'fact', 'k2', 'active fact two', 0.9, 'active'),
		        ('sem-pruned', 'fact', 'k3', 'a pruned fact', 0.1, 'pruned')`); err != nil {
		t.Fatal(err)
	}

	// Healthy baseline: triggers created FTS rows on insert, so no active row is dark.
	healthy, err := store.MemoryIndexHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if healthy.ActiveSemantic != 2 {
		t.Fatalf("ActiveSemantic = %d, want 2", healthy.ActiveSemantic)
	}
	if healthy.FTSDegraded() {
		t.Fatalf("fresh corpus must not be FTS-degraded, missing=%d", healthy.MissingFTSTotal())
	}

	// Simulate the dark state: hygiene deleted one active row's FTS leg, reactivation
	// healed only base memory_state (the exact CC-3 defect).
	if _, err := store.ExecContext(ctx,
		`DELETE FROM memory_fts WHERE source_table='semantic_memory' AND source_id='sem-a'`); err != nil {
		t.Fatal(err)
	}

	degraded, err := store.MemoryIndexHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if degraded.SemanticMissingFTS != 1 {
		t.Fatalf("SemanticMissingFTS = %d, want 1 (only the active dark row)", degraded.SemanticMissingFTS)
	}
	if !degraded.FTSDegraded() {
		t.Fatal("a dark active row must make the index FTS-degraded")
	}
}
