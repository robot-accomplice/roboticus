package db

import (
	"context"
	"testing"
	"time"
)

// TestRunHygiene_ReportsIndexCoverageAfterRepair (RCA CC-3 observability): the hygiene
// report must surface the post-repair index coverage so an operator can SEE whether recall
// fully healed. A dark active memory is counted in the active total and, because the
// reactivation rebuild runs first, is no longer missing its FTS row afterward — so the
// AfterRepair deficit is 0. A non-zero value would be the red flag the gauge exists to raise.
func TestRunHygiene_ReportsIndexCoverageAfterRepair(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-cov', 'fact', 'k', 'a durable fact', 0.9, 'active')`); err != nil {
		t.Fatal(err)
	}
	// Make it dark: drop the FTS row the insert trigger created (the CC-3 decay defect).
	if _, err := store.ExecContext(ctx,
		`DELETE FROM memory_fts WHERE source_table='semantic_memory' AND source_id='sem-cov'`); err != nil {
		t.Fatal(err)
	}

	rep, err := store.RunHygiene(ctx, RetentionPolicy{QuarantineDays: 30}, time.Now())
	if err != nil {
		t.Fatalf("RunHygiene: %v", err)
	}
	if rep.ActiveMemoryTotal < 1 {
		t.Fatalf("ActiveMemoryTotal = %d, want >= 1 (the active row must be counted)", rep.ActiveMemoryTotal)
	}
	if rep.ActiveMemoryMissingFTSAfter != 0 {
		t.Fatalf("ActiveMemoryMissingFTSAfter = %d, want 0 — the reactivation rebuild should have healed the dark row", rep.ActiveMemoryMissingFTSAfter)
	}
}
