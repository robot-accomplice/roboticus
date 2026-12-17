package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestInspirationOpenLoops_ExcludesStaleAndHygienePrunesAgedLoops(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	// Seed one fresh open loop (today) and two stale ones (5 days old and 20 days old).
	if _, err := store.ExecContext(ctx, `
		INSERT INTO working_memory (id, session_id, entry_type, content, importance, created_at) VALUES
		('loop-fresh', 's1', 'unresolved_question', 'fresh open question', 8, datetime('now')),
		('loop-5d',    's1', 'unresolved_question', 'stale 5-day flight reminder', 9, datetime('now', '-5 days')),
		('loop-20d',   's1', 'assumption',          'very stale 20-day assumption', 9, datetime('now', '-20 days'))`); err != nil {
		t.Fatal(err)
	}

	// LoadReflectionInputs with default 3-day max age must return ONLY loop-fresh.
	inputs, err := NewInspirationRepository(store).LoadReflectionInputs(ctx, 0, 0, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs.Loops) != 1 || inputs.Loops[0].Ref != "working_memory:loop-fresh" {
		t.Fatalf("expected only loop-fresh within 3-day window, got %+v", inputs.Loops)
	}

	// repairAgencyChurnArtifacts must prune loop-20d (> 14 days) while keeping loop-fresh.
	if _, _, _, err := store.repairAgencyChurnArtifacts(ctx, 30, time.Now()); err != nil {
		t.Fatal(err)
	}
	var remaining20d, remainingFresh int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM working_memory WHERE id = 'loop-20d'`).Scan(&remaining20d)
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM working_memory WHERE id = 'loop-fresh'`).Scan(&remainingFresh)
	if remaining20d != 0 || remainingFresh != 1 {
		t.Fatalf("after hygiene: remaining20d=%d remainingFresh=%d, want 0 and 1", remaining20d, remainingFresh)
	}
}
