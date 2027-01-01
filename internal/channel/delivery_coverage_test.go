package channel

import (
	"testing"

	"roboticus/internal/testutil"
)

func TestDeliveryQueue_EnqueueAndPending(t *testing.T) {
	store := testutil.TempStore(t)
	dq := NewDeliveryQueue(store)

	dq.Enqueue("telegram", "user1", "test message")

	if dq.pending.Len() != 1 {
		t.Errorf("pending count = %d, want 1", dq.pending.Len())
	}
}

func TestDeliveryQueue_MultipleEnqueueCoverage(t *testing.T) {
	store := testutil.TempStore(t)
	dq := NewDeliveryQueue(store)

	dq.Enqueue("telegram", "user1", "msg1")
	dq.Enqueue("discord", "user2", "msg2")
	dq.Enqueue("signal", "user3", "msg3")

	if dq.pending.Len() != 3 {
		t.Errorf("pending count = %d, want 3", dq.pending.Len())
	}
}

func TestRouter_CreationCoverage(t *testing.T) {
	store := testutil.TempStore(t)
	dq := NewDeliveryQueue(store)
	router := NewRouter(dq)
	if router == nil {
		t.Fatal("router should not be nil")
	}
}

// TestDeliveryQueue_IdempotencyKeySurvivesRestart pins the v1.2.0 fix: the
// idempotency_key is now persisted and reloaded, so a duplicate enqueue is
// deduped even across a daemon restart. Before the fix the column was never
// written, so a recovered item carried an empty key and the same logical
// message would re-enqueue (and resend).
func TestDeliveryQueue_IdempotencyKeySurvivesRestart(t *testing.T) {
	store := testutil.TempStore(t)
	dq := NewDeliveryQueue(store)
	id1 := dq.EnqueueWithOptions("telegram", "user1", "hello", "msg-key-1", 5)
	if id1 == "" {
		t.Fatal("enqueue returned empty id")
	}

	// Fresh queue recovers from the same store (simulated restart).
	dq2 := NewDeliveryQueue(store)
	if dq2.pending.Len() != 1 {
		t.Fatalf("recovered %d items, want 1", dq2.pending.Len())
	}

	// Re-enqueue the SAME idempotency key on the recovered queue: must dedup to
	// the existing item, not add a duplicate.
	id2 := dq2.EnqueueWithOptions("telegram", "user1", "hello", "msg-key-1", 5)
	if id2 != id1 {
		t.Fatalf("dedup across restart failed: id2=%s, want existing %s", id2, id1)
	}
	if dq2.pending.Len() != 1 {
		t.Fatalf("duplicate enqueued across restart: pending=%d, want 1", dq2.pending.Len())
	}
}
