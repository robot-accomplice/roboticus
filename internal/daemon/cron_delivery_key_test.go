package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/db"
	"roboticus/internal/schedule"
)

func cronDeliveryQueue(t *testing.T) (*channel.DeliveryQueue, *db.Store) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "crondel.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return channel.NewDeliveryQueue(store), store
}

func cronJob(occurrence string) *schedule.CronJob {
	return &schedule.CronJob{
		ID:                "job-1",
		Name:              "digest",
		DeliveryMode:      "channel",
		DeliveryChannel:   "telegram",
		DeliveryRecipient: "chat-1",
		RunOccurrenceID:   occurrence,
	}
}

func queuedKeys(t *testing.T, store *db.Store) []string {
	t.Helper()
	rows, err := store.QueryContext(context.Background(),
		`SELECT idempotency_key FROM delivery_queue ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}

// THE DEFECT (KOP-110 (#344) part 2). enqueueCronOutcomeForDelivery called plain Enqueue, which hardcodes an
// empty idempotency key -- so scheduled-task outbound messages had no dedup at all, on a queue that
// already supported it. The mechanism existed and was simply not given a key.
//
// Asserting on the KEY rather than on a duplicate count is deliberate: a test that only counted rows
// would pass for a key that is present but constant, which is a delivery outage rather than a fix.
func TestEnqueueCronOutcome_CarriesAnOccurrenceScopedKey(t *testing.T) {
	dq, store := cronDeliveryQueue(t)

	if err := enqueueCronOutcomeForDelivery(dq, cronJob("occ-1"), "today's digest"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	keys := queuedKeys(t, store)
	if len(keys) != 1 {
		t.Fatalf("expected one queued message, got %d", len(keys))
	}
	if keys[0] == "" {
		t.Fatal("the cron delivery carries no idempotency key: a retry of this firing enqueues a second copy of the same digest")
	}
	if keys[0] != "cron:job-1:occ-1" {
		t.Errorf("key = %q; it must be scoped to the job AND the occurrence, or it either fails to dedupe a retry or wrongly dedupes the next run", keys[0])
	}
}

// A retry of the SAME firing must not produce a second message.
func TestEnqueueCronOutcome_RetryOfTheSameFiringIsDeduped(t *testing.T) {
	dq, store := cronDeliveryQueue(t)

	_ = enqueueCronOutcomeForDelivery(dq, cronJob("occ-1"), "today's digest")
	// The retry re-runs the whole turn, so the content can differ slightly; the OCCURRENCE is what
	// makes it the same message.
	_ = enqueueCronOutcomeForDelivery(dq, cronJob("occ-1"), "today's digest (regenerated)")

	if got := len(queuedKeys(t, store)); got != 1 {
		t.Errorf("%d messages queued for one firing: the operator receives a duplicate digest", got)
	}
}

// ...and the NEXT firing must go out. Suppressing it would be a silent delivery outage, which is
// worse than the duplicate this whole mechanism exists to prevent.
func TestEnqueueCronOutcome_NextFiringIsNotSuppressed(t *testing.T) {
	dq, store := cronDeliveryQueue(t)

	_ = enqueueCronOutcomeForDelivery(dq, cronJob("occ-1"), "monday digest")
	_ = enqueueCronOutcomeForDelivery(dq, cronJob("occ-2"), "tuesday digest")

	if got := len(queuedKeys(t, store)); got != 2 {
		t.Errorf("%d messages queued for two firings: tomorrow's digest was deduped against today's and never reaches the operator", got)
	}
}

// A job dispatched with NO occurrence id (the run-now route, which mints none) must fall back to no
// key rather than to a constant. A shared constant would dedupe every manual run against the first.
func TestEnqueueCronOutcome_NoOccurrenceFallsBackToNoKeyNotAConstant(t *testing.T) {
	dq, store := cronDeliveryQueue(t)

	_ = enqueueCronOutcomeForDelivery(dq, cronJob(""), "manual run one")
	_ = enqueueCronOutcomeForDelivery(dq, cronJob(""), "manual run two")

	keys := queuedKeys(t, store)
	if len(keys) != 2 {
		t.Fatalf("%d messages queued for two manual runs: a constant fallback key deduped them", len(keys))
	}
	for _, k := range keys {
		if k != "" {
			t.Errorf("expected an empty key when there is no occurrence to scope to, got %q", k)
		}
	}
}
