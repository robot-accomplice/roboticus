package db

import (
	"context"
	"sync"
	"testing"
)

// The claim must be atomic. A SELECT-then-INSERT would leave a window for a second sender to read
// "not present", and the whole point is the concurrent and crash-adjacent paths where that window
// is exactly what happens. INSERT ... ON CONFLICT DO NOTHING with rows-affected as the verdict has
// no such window; this proves it by racing senders at one key.
func TestMailOutbox_ExactlyOneClaimantWinsUnderConcurrency(t *testing.T) {
	store := openTestStore(t)
	outbox := NewMailOutbox(store)
	ctx := context.Background()

	const claimants = 8
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		wins  int
		start sync.WaitGroup
	)
	start.Add(1)
	for i := 0; i < claimants; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start.Wait()
			ok, err := outbox.ClaimSend(ctx, "turn-1:call-1", "ops@example.com")
			if err != nil {
				return
			}
			if ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	start.Done()
	wg.Wait()

	if wins != 1 {
		t.Errorf("%d claimants won the same key, want exactly 1: every winner sends an email", wins)
	}
}

// Different messages must not block each other. A claim keyed too coarsely would suppress unrelated
// mail, which is silent message LOSS -- a worse failure than the duplicate it prevents.
func TestMailOutbox_DistinctKeysAreIndependent(t *testing.T) {
	store := openTestStore(t)
	outbox := NewMailOutbox(store)
	ctx := context.Background()

	for _, key := range []string{"turn-1:call-1", "turn-1:call-2", "turn-2:call-1"} {
		ok, err := outbox.ClaimSend(ctx, key, "ops@example.com")
		if err != nil {
			t.Fatalf("claim %s: %v", key, err)
		}
		if !ok {
			t.Errorf("key %s was refused; distinct messages must each be sendable", key)
		}
	}
}

// A failed send must release its claim, or one SMTP blip cancels that message permanently: the
// retry finds its own abandoned claim and skips. Silent mail loss, caused by the dedup.
func TestMailOutbox_ReleaseLetsALegitimateRetryThrough(t *testing.T) {
	store := openTestStore(t)
	outbox := NewMailOutbox(store)
	ctx := context.Background()
	const key = "turn-1:call-1"

	if ok, _ := outbox.ClaimSend(ctx, key, "ops@example.com"); !ok {
		t.Fatal("first claim must win")
	}
	if ok, _ := outbox.ClaimSend(ctx, key, "ops@example.com"); ok {
		t.Fatal("second claim must lose while the first is held")
	}

	outbox.ReleaseSend(ctx, key)

	if ok, _ := outbox.ClaimSend(ctx, key, "ops@example.com"); !ok {
		t.Error("after a released (failed) send, the retry must be able to claim: otherwise one SMTP blip loses the message for good")
	}
}
