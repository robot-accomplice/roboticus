package db

import (
	"context"
	"roboticus/internal/core"
	"testing"
	"time"
)

// The demote->delete reversal window must be REAL, not nominal. core.DefaultMemoryStaleDays documents
// a 45-day window in which a demoted memory can still be recovered, but RunHygiene runs
// repairColdMemory (active -> stale at 90d uncontacted) and repairAgedStaleMemory (DELETE stale)
// in the SAME sweep, and the delete cut on created_at -- so every row demoted in a sweep was
// necessarily older than the delete cutoff too and was destroyed in the same pass. The window was
// zero days wide, the deletion is a hard DELETE (no state flip a migration could later heal), and
// it runs daily on every install. The window must therefore be measured from WHEN THE ROW WAS
// DEMOTED, which is what demoted_at records.
func TestRunHygiene_DemotedMemoryKeepsItsReversalWindowBeforeDeletion(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// A memory that has gone uncontacted long enough to be demoted this sweep.
	id := NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state, created_at, last_contacted_at)
		 VALUES (?, 'fact', 'a fact worth keeping', 5, 'active', ?, ?)`,
		id, now.AddDate(0, 0, -100).Format("2006-01-02 15:04:05"),
		now.AddDate(0, 0, -100).Format("2006-01-02 15:04:05")); err != nil {
		t.Fatal(err)
	}

	if _, err := store.RunHygiene(ctx, RetentionPolicy{}, now); err != nil {
		t.Fatal(err)
	}

	var state string
	err := store.QueryRowContext(ctx, `SELECT memory_state FROM episodic_memory WHERE id = ?`, id).Scan(&state)
	if err != nil {
		t.Fatalf("the demoted memory was DELETED in the same sweep that demoted it -- the documented "+
			"%d-day reversal window is zero days wide and the loss is irreversible: %v",
			core.DefaultMemoryStaleDays, err)
	}
	if state != "stale" {
		t.Fatalf("memory_state = %q, want stale (demoted but retained)", state)
	}

	// Past the window, it is reclaimed -- the window is a delay, not a reprieve.
	if _, err := store.RunHygiene(ctx, RetentionPolicy{}, now.AddDate(0, 0, core.DefaultMemoryStaleDays+1)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM episodic_memory WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("stale memory past the %d-day window must be reclaimed, still present", core.DefaultMemoryStaleDays)
	}
}
