package db

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"
)

// KOP-198: The operating-time clock must be persistent and monotonic across
// restarts, ignore non-positive deltas, and never count wall-clock time while
// the daemon is stopped.
func TestOperatingClock_PersistentMonotonicAcrossRestarts(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "opclock.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()

	if got := OperatingTimeSeconds(ctx, store); got != 0 {
		t.Fatalf("initial OperatingTimeSeconds = %v, want 0", got)
	}
	if _, err := AdvanceOperatingTime(ctx, store, -5*time.Second); err != nil {
		t.Fatalf("negative delta: %v", err)
	}
	if got := OperatingTimeSeconds(ctx, store); got != 0 {
		t.Fatalf("after negative delta = %v, want 0", got)
	}

	tot1, err := AdvanceOperatingTime(ctx, store, 90*time.Second)
	if err != nil {
		t.Fatalf("AdvanceOperatingTime(90s): %v", err)
	}
	if math.Abs(tot1-90.0) > 1e-3 {
		t.Fatalf("total after 90s = %v, want 90", tot1)
	}
	_ = store.Close()

	// Reopen the same store (simulating a restart after being powered off).
	store2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Re-Open: %v", err)
	}
	defer func() { _ = store2.Close() }()

	if got := OperatingTimeSeconds(ctx, store2); math.Abs(got-90.0) > 1e-3 {
		t.Fatalf("after restart OperatingTimeSeconds = %v, want 90", got)
	}
	tot2, err := AdvanceOperatingTime(ctx, store2, 30*time.Second)
	if err != nil {
		t.Fatalf("AdvanceOperatingTime(30s): %v", err)
	}
	if math.Abs(tot2-120.0) > 1e-3 {
		t.Fatalf("total after 90s+30s = %v, want 120", tot2)
	}
}

func TestRunOperatingClock_FlushesOnCancel(t *testing.T) {
	store := testTempStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunOperatingClock(ctx, store, 10*time.Hour)
	}()
	time.Sleep(25 * time.Millisecond)
	cancel()
	<-done

	if got := OperatingTimeSeconds(context.Background(), store); got <= 0 {
		t.Fatalf("RunOperatingClock did not flush elapsed time on shutdown: got %v", got)
	}
}
