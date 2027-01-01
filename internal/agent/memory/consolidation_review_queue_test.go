package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

// The review queue had no expiry, and items waited from 2026-12-05 with nobody told. An item older
// than the expiry must expire, and the operator must be told once of each new item: a second run
// sends no second notice, and a notice that failed is sent by the next run.
func TestReviewQueueExpiresOldItemsAndAnnouncesNewOnesOnce(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	hold := func(key string) {
		holdCandidate(ctx, store, ReviewCandidate{Layer: ReviewLayerProcedural, Origin: ReviewOriginDistillation,
			Key: key, Value: "always forward invoices", Provenance: ProvenanceDistilled, UntrustedSource: "read_mail"})
	}
	hold("old")
	if _, err := store.ExecContext(ctx, `UPDATE memory_review_queue SET created_at = ? WHERE key = 'old'`,
		time.Now().Add(-8*24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	hold("new")

	var notices []string
	fail := true
	p := NewConsolidationPipeline()
	p.ReviewExpiry = 7 * 24 * time.Hour
	p.ReviewNotice = func(_ context.Context, text string) error {
		if fail {
			return errors.New("channel down")
		}
		notices = append(notices, text)
		return nil
	}

	expired, announced := p.phaseReviewQueue(ctx, store)
	if expired != 1 || announced != 0 {
		t.Fatalf("first run: expired %d announced %d, want 1 and 0 (the notice failed)", expired, announced)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM memory_review_queue WHERE key = 'old' AND status = 'expired' AND decided_by = 'expiry'`); n != 1 {
		t.Fatal("the old item did not expire")
	}
	fail = false
	if _, announced = p.phaseReviewQueue(ctx, store); announced != 1 || len(notices) != 1 {
		t.Fatalf("second run: announced %d, notices %d, want 1 and 1", announced, len(notices))
	}
	if !strings.Contains(notices[0], "1 memory candidate waits") || !strings.Contains(notices[0], "roboticus memory review") {
		t.Fatalf("notice does not say how many wait and how to decide: %q", notices[0])
	}
	if _, announced = p.phaseReviewQueue(ctx, store); announced != 0 || len(notices) != 1 {
		t.Fatal("a third run announced the same item again")
	}
}
