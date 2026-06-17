package db

import (
	"context"
	"testing"
	"time"
)

// TestX402PaymentsRepository_RecordAndSum verifies the spend-ledger contract the
// treasury budget gate depends on: recorded payments sum within the window, and
// the window boundary is honored. A wrong window would let the hourly/daily gate
// over- or under-count and either block legitimate spend or allow overspend.
func TestX402PaymentsRepository_RecordAndSum(t *testing.T) {
	store := testTempStore(t)
	repo := NewX402PaymentsRepository(store)
	ctx := context.Background()

	if err := repo.RecordPayment(ctx, 100, "0xabc"); err != nil {
		t.Fatalf("RecordPayment: %v", err)
	}
	if err := repo.RecordPayment(ctx, 250, "0xdef"); err != nil {
		t.Fatalf("RecordPayment: %v", err)
	}

	// Trailing hour includes both (350 cents).
	total, err := repo.SumSince(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("SumSince: %v", err)
	}
	if total != 350 {
		t.Errorf("SumSince(-1h) = %d cents, want 350", total)
	}

	// A future cutoff excludes everything — a stale/forward cutoff must not
	// over-count against the budget.
	total, err = repo.SumSince(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("SumSince future: %v", err)
	}
	if total != 0 {
		t.Errorf("SumSince(future) = %d cents, want 0", total)
	}
}

// TestX402PaymentsRepository_EmptyLedgerSumsZero verifies an empty ledger sums to
// zero (not an error), so the gate treats "no recent spend" as zero spend.
func TestX402PaymentsRepository_EmptyLedgerSumsZero(t *testing.T) {
	store := testTempStore(t)
	repo := NewX402PaymentsRepository(store)
	total, err := repo.SumSince(context.Background(), time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("SumSince: %v", err)
	}
	if total != 0 {
		t.Errorf("empty ledger sum = %d, want 0", total)
	}
}
