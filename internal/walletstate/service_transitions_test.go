package walletstate

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/db"
)

// seedServiceRequestWithStatus inserts a paid-service request in a chosen state, quoted at 10 USDC
// to 0xrecipient, with an expiry in the future.
func seedServiceRequestWithStatus(t *testing.T, store *db.Store, id, status string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO service_requests
		   (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at)
		 VALUES (?,?,?,?,?,?,?,?,datetime('now','+1 hour'))`,
		id, "svc-1", "peer-1", "{}", status, 10.0, "USDC", "0xrecipient"); err != nil {
		t.Fatalf("seed service request: %v", err)
	}
}

func serviceStatus(t *testing.T, store *db.Store, id string) string {
	t.Helper()
	var status string
	if err := store.QueryRowContext(context.Background(),
		`SELECT status FROM service_requests WHERE id = ?`, id).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	return status
}

// eventOutcomes returns the audit outcomes recorded for a request, oldest first.
func eventOutcomes(t *testing.T, store *db.Store, id string) []string {
	t.Helper()
	rows, err := store.QueryContext(context.Background(),
		`SELECT outcome FROM service_request_events WHERE request_id = ? ORDER BY id`, id)
	if err != nil {
		t.Fatalf("read service_request_events: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var outcome string
		if err := rows.Scan(&outcome); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		out = append(out, outcome)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate events: %v", err)
	}
	return out
}

// An unpaid request must never jump to "fulfilled": that would deliver paid work without
// payment. The guard must refuse it, leave the row unchanged and record the refusal.
func TestTransitionServiceTask_RefusesIllegalTransition(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req-skip", "quoted")

	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-skip", "fulfilled")
	if err == nil {
		t.Fatal("quoted -> fulfilled was accepted; an unpaid request must not be fulfilled")
	}
	if got := serviceStatus(t, store, "req-skip"); got != "quoted" {
		t.Fatalf("status = %q after a refused transition, want quoted", got)
	}
	if got := eventOutcomes(t, store, "req-skip"); len(got) != 1 || got[0] != "refused" {
		t.Fatalf("audit outcomes = %v, want [refused]", got)
	}
}

// A tx hash alone proves nothing: anyone can paste any hash. Marking a request paid without a
// matching amount and recipient lets a caller get paid work for free.
func TestTransitionServiceTask_RefusesPaidWithoutProof(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req-unproven", "quoted")

	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-unproven", "payment_verified",
		ServiceTaskTransition{PaymentTxHash: "0xdeadbeef"})
	if err == nil {
		t.Fatal("payment_verified without amount/recipient proof was accepted")
	}
	if got := serviceStatus(t, store, "req-unproven"); got != "quoted" {
		t.Fatalf("status = %q, want quoted", got)
	}
	if got := paymentTxHash(t, store, "req-unproven"); got != "" {
		t.Fatalf("payment_tx_hash = %q was stored for a refused payment", got)
	}
	if got := eventOutcomes(t, store, "req-unproven"); len(got) != 1 || got[0] != "refused" {
		t.Fatalf("audit outcomes = %v, want [refused]", got)
	}
}

// A completed request is terminal. Re-opening it would let the same payment buy the work twice.
func TestTransitionServiceTask_RefusesLeavingTerminalState(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req-done", "fulfilled")

	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-done", "in_progress")
	if err == nil {
		t.Fatal("fulfilled -> in_progress was accepted; terminal states must stay terminal")
	}
	if errors.Is(err, db.ErrNoRowsAffected) {
		t.Fatalf("refusal of an existing row reported as not-found: %v", err)
	}
	if got := serviceStatus(t, store, "req-done"); got != "fulfilled" {
		t.Fatalf("status = %q, want fulfilled", got)
	}
}

// A legal step must still work and leave an accepted audit row, so the trail shows who moved it.
func TestTransitionServiceTask_AcceptedTransitionIsAudited(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req-start", "pending")

	if _, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-start", "in_progress"); err != nil {
		t.Fatalf("pending -> in_progress: %v", err)
	}
	if got := eventOutcomes(t, store, "req-start"); len(got) != 1 || got[0] != "accepted" {
		t.Fatalf("audit outcomes = %v, want [accepted]", got)
	}
}
