package channel

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// THE WINDOW THIS CLOSES. KOP-110 (#344) gave outbound mail a PRIMARY KEY on its idempotency key, so the
// INSERT either wins the claim or conflicts in one statement. The delivery queue got the same
// FEATURE and not the same MECHANISM: a plain index, plus a SELECT-then-INSERT guarded by an
// in-process mutex.
//
// A mutex serializes goroutines inside one process. It does nothing across two processes on the same
// state.db -- a deploy overlap, a CLI run beside the daemon, a stray second daemon -- and nothing at
// all for a future caller that reaches the queue without going through that one locked method. This
// asserts the DATABASE refuses the duplicate, which is the only guard that holds in those cases.
//
// The insert is issued directly rather than through EnqueueWithOptions on purpose: routing through
// the locked method would test the mutex, which is precisely the guard that does not generalise.
func TestDeliveryQueue_DatabaseRefusesADuplicateIdempotencyKey(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	insert := func(id, key string) error {
		_, err := store.ExecContext(ctx,
			`INSERT INTO delivery_queue (id, channel, recipient_id, content, idempotency_key)
			 VALUES (?, 'telegram', 'r1', 'hello', ?)`, id, key)
		return err
	}

	if err := insert(db.NewID(), "turn-42-report"); err != nil {
		t.Fatalf("first enqueue must succeed: %v", err)
	}
	if err := insert(db.NewID(), "turn-42-report"); err == nil {
		t.Error("a second row carrying the SAME idempotency key was accepted. The in-process mutex " +
			"cannot see a second process, so the database has to be the thing that refuses this -- " +
			"otherwise the message is delivered twice.")
	}
}

// The index is PARTIAL, and it has to be: idempotency_key is NOT NULL DEFAULT ”, so most rows carry
// no key. A plain UNIQUE would make the second keyless message a constraint violation and break
// ordinary delivery entirely.
func TestDeliveryQueue_KeylessRowsAreNotConstrained(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO delivery_queue (id, channel, recipient_id, content)
			 VALUES (?, 'telegram', 'r1', 'no key here')`, db.NewID()); err != nil {
			t.Fatalf("keyless enqueue %d must succeed; most messages have no idempotency key: %v", i, err)
		}
	}
}
