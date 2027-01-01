package maildb

import (
	"context"
	"reflect"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/mail"
	"roboticus/internal/testutil"
)

// Every mail outcome must map to the value db SQL reads. A missing mapping would make a send's
// result unrecordable, so the row would stay "claimed" forever.
func TestEveryMailOutcomeMapsToItsStoredValue(t *testing.T) {
	ctx := context.Background()
	store := testutil.TempStore(t)
	ledger := NewLedger(store)
	for outcome, stored := range map[string]string{
		mail.OutcomeClaimed:  db.MailOutcomeClaimed,
		mail.OutcomeReleased: db.MailOutcomeReleased,
		mail.OutcomeSent:     db.MailOutcomeSent,
		mail.OutcomeUnknown:  db.MailOutcomeUnknown,
	} {
		key := "k-" + outcome
		if _, err := ledger.ClaimSend(ctx, key, "a@example.com", "h"); err != nil {
			t.Fatal(err)
		}
		if err := ledger.RecordOutcome(ctx, key, outcome, ""); err != nil {
			t.Fatalf("RecordOutcome(%q): %v", outcome, err)
		}
		var got string
		if err := store.QueryRowContext(ctx, `SELECT outcome FROM mail_outbox WHERE idempotency_key = ?`, key).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != stored {
			t.Errorf("outcome %q stored as %q, want %q", outcome, got, stored)
		}
	}
}

// Free text must not reach the column: db SQL decides what to re-take and what to keep by it.
func TestUnknownOutcomeIsRefused(t *testing.T) {
	ctx := context.Background()
	ledger := NewLedger(testutil.TempStore(t))
	if _, err := ledger.ClaimSend(ctx, "k", "a@example.com", "h"); err != nil {
		t.Fatal(err)
	}
	if err := ledger.RecordOutcome(ctx, "k", "delivered", ""); err == nil {
		t.Fatal("RecordOutcome accepted an outcome with no stored value")
	}
}

// The dedup verdicts must survive the mapping: a duplicate read as a win sends a second email.
func TestClaimVerdictsComeThroughTheAdapter(t *testing.T) {
	ctx := context.Background()
	ledger := NewLedger(testutil.TempStore(t))
	steps := []struct {
		name, hash string
		release    bool
		want       mail.ClaimStatus
	}{
		{"first claim", "h1", false, mail.ClaimWon},
		{"same payload again", "h1", false, mail.ClaimDuplicate},
		{"other payload", "h2", false, mail.ClaimPayloadMismatch},
		{"released, same payload", "h1", true, mail.ClaimWon},
	}
	for _, s := range steps {
		if s.release {
			if err := ledger.RecordOutcome(ctx, "k", mail.OutcomeReleased, "refused"); err != nil {
				t.Fatal(err)
			}
		}
		got, err := ledger.ClaimSend(ctx, "k", "a@example.com", s.hash)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if got != s.want {
			t.Errorf("%s: verdict %v, want %v", s.name, got, s.want)
		}
	}
}

// A reply threads from LatestWith, so every field must round-trip, Direction and References too.
func TestThreadRecordRoundTrips(t *testing.T) {
	ctx := context.Background()
	threads := NewThreads(testutil.TempStore(t), "")
	want := mail.MessageRecord{
		MessageID: "<m2@x>", ThreadID: "<m1@x>", Direction: mail.DirectionOutbound,
		Correspondent: "bob@example.com", InReplyTo: "<m1@x>",
		References: []string{"<m0@x>", "<m1@x>"}, Subject: "Re: hi",
	}
	if err := threads.RecordMessage(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := threads.LatestWith(ctx, "bob@example.com")
	if err != nil || !ok {
		t.Fatalf("LatestWith: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
}

// A nil store wires nothing: the callers check for nil, because a nil pointer in an interface is
// not a nil interface.
func TestNilStoreGivesNilAdapters(t *testing.T) {
	if NewLedger(nil) != nil || NewThreads(nil, "") != nil {
		t.Fatal("a nil store must give nil adapters")
	}
}
