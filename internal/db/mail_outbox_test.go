package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"kopos/internal/mail"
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
			st, err := outbox.ClaimSend(ctx, "turn-1:call-1", "ops@example.com", "h")
			if err != nil {
				return
			}
			if st == mail.ClaimWon {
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
		st, err := outbox.ClaimSend(ctx, key, "ops@example.com", "h")
		if err != nil {
			t.Fatalf("claim %s: %v", key, err)
		}
		if st != mail.ClaimWon {
			t.Errorf("key %s was refused; distinct messages must each be sendable", key)
		}
	}
}

func claim(t *testing.T, o *MailOutbox, key, hash string) mail.ClaimStatus {
	t.Helper()
	st, err := o.ClaimSend(context.Background(), key, "ops@example.com", hash)
	if err != nil {
		t.Fatalf("claim %s: %v", key, err)
	}
	return st
}

// A released claim (the server provably never got the message) must let the SAME message through
// again, or one SMTP blip cancels it permanently: the retry finds its own abandoned claim and
// skips. Silent mail loss, caused by the dedup.
func TestMailOutbox_ReleaseLetsALegitimateRetryThrough(t *testing.T) {
	outbox := NewMailOutbox(openTestStore(t))
	ctx := context.Background()
	const key = "turn-1:call-1"

	if claim(t, outbox, key, "h1") != mail.ClaimWon {
		t.Fatal("first claim must win")
	}
	if claim(t, outbox, key, "h1") != mail.ClaimDuplicate {
		t.Fatal("second claim of the same payload must be a duplicate while the first is held")
	}
	if err := outbox.RecordOutcome(ctx, key, mail.OutcomeReleased, "dial: connection refused"); err != nil {
		t.Fatal(err)
	}
	if claim(t, outbox, key, "h1") != mail.ClaimWon {
		t.Error("after a released (failed) send, the retry must be able to claim")
	}
}

// The key alone is not the identity: the same key with different content must be refused, whether
// the earlier claim is live, sent, unknown, or released.
func TestMailOutbox_SameKeyDifferentPayloadIsAMismatch(t *testing.T) {
	outbox := NewMailOutbox(openTestStore(t))
	ctx := context.Background()

	for _, outcome := range []string{mail.OutcomeClaimed, mail.OutcomeSent, mail.OutcomeUnknown, mail.OutcomeReleased} {
		key := "turn-1:" + outcome
		claim(t, outbox, key, "approved")
		if outcome != mail.OutcomeClaimed {
			if err := outbox.RecordOutcome(ctx, key, outcome, "d"); err != nil {
				t.Fatal(err)
			}
		}
		if got := claim(t, outbox, key, "other"); got != mail.ClaimPayloadMismatch {
			t.Errorf("outcome %q: a different payload under the same key got status %v, want mismatch", outcome, got)
		}
	}
}

// RecordOutcome must keep the exact error text, and a row with outcome 'unknown' must keep
// suppressing the same payload so the retry cannot send a second copy.
func TestMailOutbox_UnknownKeepsTheClaimAndTheErrorText(t *testing.T) {
	store := openTestStore(t)
	outbox := NewMailOutbox(store)
	const key, detail = "turn-1:call-1", "close body: read tcp 127.0.0.1:1: i/o timeout"

	claim(t, outbox, key, "h1")
	if err := outbox.RecordOutcome(context.Background(), key, mail.OutcomeUnknown, detail); err != nil {
		t.Fatal(err)
	}
	if claim(t, outbox, key, "h1") != mail.ClaimDuplicate {
		t.Error("an unknown send must keep suppressing a retry of the same payload")
	}
	var outcome, got string
	if err := store.QueryRowContext(context.Background(),
		`SELECT outcome, outcome_detail FROM mail_outbox WHERE idempotency_key = ?`, key).Scan(&outcome, &got); err != nil {
		t.Fatal(err)
	}
	if outcome != mail.OutcomeUnknown || got != detail {
		t.Errorf("row = (%q, %q), want (%q, %q)", outcome, got, mail.OutcomeUnknown, detail)
	}
	if err := outbox.RecordOutcome(context.Background(), "no-such-key", mail.OutcomeSent, ""); err == nil {
		t.Error("recording an outcome for a missing row must fail loudly, not land nowhere")
	}
}

// A claim written before payload binding has no hash and cannot be compared. It must read as a
// duplicate, not a mismatch: it was already claimed, and refusing would hide that.
func TestMailOutbox_LegacyRowWithoutHashIsADuplicate(t *testing.T) {
	store := openTestStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO mail_outbox (idempotency_key, recipient) VALUES ('legacy', 'ops@example.com')`); err != nil {
		t.Fatal(err)
	}
	if got := claim(t, NewMailOutbox(store), "legacy", "h1"); got != mail.ClaimDuplicate {
		t.Errorf("a pre-migration claim got status %v, want duplicate", got)
	}
}

// An 'unknown' row is the only record that a send was ambiguous, so age pruning must not delete it.
// The control rows prove the prune ran and still removes the ordinary ones.
func TestMailOutbox_AgePruneKeepsUnknownOutcomeRows(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	aged := now.AddDate(0, 0, reclamationProbeAge).Format("2006-01-02 15:04:05")

	for _, r := range []struct{ key, outcome string }{
		{"k-unknown", mail.OutcomeUnknown}, {"k-sent", mail.OutcomeSent}, {"k-released", mail.OutcomeReleased},
		{"k-claimed", mail.OutcomeClaimed},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO mail_outbox (idempotency_key, recipient, outcome, created_at) VALUES (?, 'ops@example.com', ?, ?)`,
			r.key, r.outcome, aged); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO mail_outbox (idempotency_key, recipient, created_at) VALUES ('k-legacy', 'ops@example.com', ?)`, aged); err != nil {
		t.Fatal(err)
	}

	if _, err := store.repairAgedTelemetry(ctx, 30, now); err != nil {
		t.Fatal(err)
	}

	var keys []string
	rows, err := store.QueryContext(ctx, `SELECT idempotency_key FROM mail_outbox`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	if len(keys) != 1 || keys[0] != "k-unknown" {
		t.Errorf("rows left after the age prune = %v, want only [k-unknown]", keys)
	}
}
