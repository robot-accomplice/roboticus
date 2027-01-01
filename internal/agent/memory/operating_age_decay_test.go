package memory

import (
	"context"
	"math"
	"testing"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// KOP-198: A memory written with operating_age_sec must age by lived operating
// time, NOT calendar wall-clock time spent powered off.
func TestOperatingAgeDecay_IgnoresPoweredOffCalendarTime(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed cumulative operating time at 1,000 seconds when the memory is written.
	if _, err := db.AdvanceOperatingTime(ctx, store, 1000*time.Second); err != nil {
		t.Fatalf("AdvanceOperatingTime: %v", err)
	}
	// Write an episodic row with importance=1, operating_age_sec=1000, and wall-clock created_at 60 days ago.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state, operating_age_sec, created_at)
		 VALUES ('ep-op-1', 'turn', 'critical fact from before vacation', 1, 'active', 1000.0, datetime('now', '-60 days'))`,
	); err != nil {
		t.Fatalf("insert episodic_memory: %v", err)
	}

	// Only 1 operating hour (3,600s) has elapsed while powered on (despite 60 calendar days off).
	if _, err := db.AdvanceOperatingTime(ctx, store, time.Hour); err != nil {
		t.Fatalf("AdvanceOperatingTime(+1h): %v", err)
	}

	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	ages := mr.loadEpisodicContentAges(ctx, []string{"ep-op-1"}, "active")
	got, ok := ages["ep-op-1"]
	if !ok {
		t.Fatal("expected ep-op-1 in loadEpisodicContentAges")
	}
	wantDays := 1.0 / 24.0
	if math.Abs(got.ageDays-wantDays) > 0.01 {
		t.Fatalf("ageDays = %.4f, want ~%.4f (1 operating hour, not 60 calendar days)", got.ageDays, wantDays)
	}

	// Pruning must NOT cull ep-op-1 because only 1 operating hour has elapsed.
	pipe := NewConsolidationPipeline()
	if pruned := pipe.phasePruning(ctx, store); pruned != 0 {
		t.Fatalf("phasePruning culled %d row(s) after only 1 operating hour; want 0", pruned)
	}

	// Advance operating time by 31 operating days: now ep-op-1 IS eligible for pruning.
	if _, err := db.AdvanceOperatingTime(ctx, store, 31*24*time.Hour); err != nil {
		t.Fatalf("AdvanceOperatingTime(+31d): %v", err)
	}
	if pruned := pipe.phasePruning(ctx, store); pruned != 1 {
		t.Fatalf("phasePruning culled %d row(s) after 31 operating days; want 1", pruned)
	}
}
