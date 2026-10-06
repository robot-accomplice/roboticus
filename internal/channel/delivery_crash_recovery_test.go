package channel

import (
	"context"
	"testing"
	"time"

	"kopos/testutil"
)

// The daemon's stranded-delivery recovery statement, copied verbatim from
// daemonBuilder.recoverStrandedDeliveries. It is duplicated here on purpose: these
// tests pin the CONTRACT between that statement and recoverFromStore, and the whole
// defect was that the two drifted apart while each looked correct alone.
const strandedRecoverySQL = `UPDATE delivery_queue SET status = 'pending', ` +
	`next_retry_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '+30 seconds') WHERE status = 'in_flight'`

// A send that crashed mid-flight must cost an attempt. It is the only bound on the
// loop: nothing else increments Attempts on the crash path (RequeueFailed fires only
// on a send that returned an error, and DrainReady does not increment at all), so if
// this does not happen the row is redelivered on every boot until someone notices a
// recipient being spammed.
func TestDeliveryQueue_RecoveringAnInFlightRowConsumesAnAttempt(t *testing.T) {
	store := testutil.TempStore(t)

	seed := NewDeliveryQueue(store)
	seed.Enqueue("telegram", "user1", "in flight when the daemon died")
	drained := seed.DrainReady()
	if len(drained) != 1 {
		t.Fatalf("expected one item to drain, got %d", len(drained))
	}
	if drained[0].Attempts != 0 {
		t.Fatalf("precondition: a freshly drained item has consumed no attempt, got %d", drained[0].Attempts)
	}
	// DrainReady persists the in-flight transition before the caller sends; the crash
	// happens here, so nothing ever confirms completion.

	recovered := NewDeliveryQueue(store)
	if recovered.pending.Len() != 1 {
		t.Fatalf("the stranded row was not recovered at all; pending = %d", recovered.pending.Len())
	}
	if got := recovered.pending[0].Attempts; got != 1 {
		t.Errorf("attempts = %d, want 1: an in-flight row recovered without consuming an attempt "+
			"can never reach max_attempts, so it resends forever instead of dead-lettering", got)
	}
}

// The daemon normalises those rows to pending AFTER the queue has read them. This test
// pins the ordering by proving what the inverted order destroys: once the marker is
// gone, the row is indistinguishable from an ordinary pending item and the attempt is
// never charged.
func TestDeliveryQueue_RecoveryStatementErasesTheEvidenceItMustRunAfter(t *testing.T) {
	store := testutil.TempStore(t)

	seed := NewDeliveryQueue(store)
	seed.Enqueue("telegram", "user1", "in flight when the daemon died")
	if len(seed.DrainReady()) != 1 {
		t.Fatal("expected one item to drain")
	}

	if _, err := store.ExecContext(context.Background(), strandedRecoverySQL); err != nil {
		t.Fatalf("recovery statement: %v", err)
	}

	tooLate := NewDeliveryQueue(store)
	if tooLate.pending.Len() != 1 {
		t.Fatalf("pending = %d, want 1", tooLate.pending.Len())
	}
	if got := tooLate.pending[0].Attempts; got != 0 {
		t.Fatalf("attempts = %d; this test documents WHY the daemon must construct the queue "+
			"before running the recovery statement. If this is no longer 0 the statement has "+
			"stopped erasing the marker and the ordering comment in phaseChannels is stale", got)
	}
}

// The cool-off only exists if the reader can parse what the writer wrote. recoverFromStore
// uses time.Parse(time.RFC3339, ...) and discards the error, so a stamp in SQLite's default
// format silently becomes the zero time, and DrainReady treats the zero time as already due.
// A 30 second delay written in the wrong format is not a shorter delay, it is no delay.
func TestDeliveryQueue_RecoveryCoolOffSurvivesTheRoundTrip(t *testing.T) {
	store := testutil.TempStore(t)

	seed := NewDeliveryQueue(store)
	seed.Enqueue("telegram", "user1", "in flight when the daemon died")
	if len(seed.DrainReady()) != 1 {
		t.Fatal("expected one item to drain")
	}
	if _, err := store.ExecContext(context.Background(), strandedRecoverySQL); err != nil {
		t.Fatalf("recovery statement: %v", err)
	}

	next := NewDeliveryQueue(store)
	if next.pending.Len() != 1 {
		t.Fatalf("pending = %d, want 1", next.pending.Len())
	}
	got := next.pending[0].NextRetryAt
	if got.IsZero() {
		t.Fatal("next_retry_at came back as the zero time, so the parse failed and was swallowed; " +
			"DrainReady will release the message immediately and the cool-off is gone")
	}
	if !got.After(time.Now()) {
		t.Errorf("next_retry_at = %v, which is already due; the statement asks for +30 seconds", got)
	}
	if len(next.DrainReady()) != 0 {
		t.Error("a message inside its cool-off was drained anyway")
	}
}
