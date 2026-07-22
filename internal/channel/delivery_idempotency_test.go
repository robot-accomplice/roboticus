package channel

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
)

func idemQueue(t *testing.T) (*DeliveryQueue, *db.Store) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "delivery.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return NewDeliveryQueue(store), store
}

// The half the in-memory scan could never cover (#344). A message already DELIVERED has left the
// pending heap, so a dedup that reads only memory stops working at the exact moment duplicates
// happen: after a successful send.
func TestEnqueue_DuplicateKeyIsRefusedAfterTheMessageWasDelivered(t *testing.T) {
	dq, store := idemQueue(t)
	const key = "cron:job-1:occurrence-1"

	first := dq.EnqueueWithOptions("telegram", "chat-1", "daily digest", key, 5)
	if first == "" {
		t.Fatal("first enqueue must succeed")
	}
	// Deliver it: the item leaves the heap, and only the durable row remains.
	items := dq.DrainReady()
	if len(items) != 1 {
		t.Fatalf("expected the item to be ready, got %d", len(items))
	}
	dq.MarkDelivered(items[0])

	second := dq.EnqueueWithOptions("telegram", "chat-1", "daily digest", key, 5)
	if second != first {
		t.Errorf("a message already DELIVERED under this key was enqueued again (%s vs %s): the operator gets a second copy", second, first)
	}
	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM delivery_queue WHERE idempotency_key = ?`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("delivery_queue holds %d rows for one logical message, want 1", n)
	}
}

// The restart case. A fresh queue over the same database rebuilds only PENDING rows, so an
// in-memory scan sees nothing -- and the durable check is the only thing standing between a restart
// and a duplicate.
func TestEnqueue_DuplicateKeyIsRefusedAcrossARestart(t *testing.T) {
	dq, store := idemQueue(t)
	const key = "cron:job-1:occurrence-1"

	first := dq.EnqueueWithOptions("telegram", "chat-1", "daily digest", key, 5)
	items := dq.DrainReady()
	dq.MarkDelivered(items[0])

	// A new queue over the same store: this is what a daemon restart looks like.
	restarted := NewDeliveryQueue(store)
	if again := restarted.EnqueueWithOptions("telegram", "chat-1", "daily digest", key, 5); again != first {
		t.Errorf("the same message was re-enqueued after a restart (%s vs %s)", again, first)
	}
}

// Distinct keys must remain independent, or the dedup becomes a delivery outage: tomorrow's digest
// suppressed by today's.
func TestEnqueue_DistinctKeysBothDeliver(t *testing.T) {
	dq, _ := idemQueue(t)

	a := dq.EnqueueWithOptions("telegram", "chat-1", "monday digest", "cron:job-1:occ-1", 5)
	b := dq.EnqueueWithOptions("telegram", "chat-1", "tuesday digest", "cron:job-1:occ-2", 5)
	if a == b || a == "" || b == "" {
		t.Errorf("two different occurrences must both be queued, got %q and %q", a, b)
	}
}

// An EMPTY key means dedup is impossible for this message, and every such message must go out. If
// the empty key were treated as a value, the first keyless message would suppress all the others.
func TestEnqueue_EmptyKeyNeverDedupes(t *testing.T) {
	dq, _ := idemQueue(t)

	a := dq.EnqueueWithOptions("telegram", "chat-1", "first", "", 5)
	b := dq.EnqueueWithOptions("telegram", "chat-1", "second", "", 5)
	if a == b {
		t.Error("two keyless messages were collapsed into one: an empty key is 'cannot dedupe', not a shared identity")
	}
}

// The key has to reach the ADAPTER, or it protects the enqueue and nothing else. The queue is
// honestly at-least-once: a crash between a successful Send and MarkDelivered re-queues the row for
// one more attempt, and only the adapter can refuse that second delivery.
func TestDeliveryWorker_PassesTheIdempotencyKeyToTheAdapter(t *testing.T) {
	dq, _ := idemQueue(t)
	const key = "cron:job-1:occurrence-1"
	dq.EnqueueWithOptions("probe", "recipient-1", "body", key, 5)

	rec := &keyRecordingAdapter{}
	worker := NewDeliveryWorker(dq, map[string]Adapter{"probe": rec}, 0)
	worker.drain(context.Background())

	if rec.gotKey != key {
		t.Errorf("the adapter received key %q, want %q: without it the last mile cannot refuse the at-least-once resend", rec.gotKey, key)
	}
}

type keyRecordingAdapter struct{ gotKey string }

func (a *keyRecordingAdapter) PlatformName() string { return "probe" }
func (a *keyRecordingAdapter) Recv(context.Context) (*InboundMessage, error) {
	return nil, nil
}
func (a *keyRecordingAdapter) Send(_ context.Context, msg OutboundMessage) error {
	a.gotKey = msg.IdempotencyKey
	return nil
}
