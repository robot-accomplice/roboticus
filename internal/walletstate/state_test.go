package walletstate

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
)

// walletTestStore opens a real migrated store: these invariants live in SQL (CASE WHEN /
// COALESCE / RowsAffected), so a mock would test a fiction rather than the money path.
func walletTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "wallet.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// seedServiceRequest inserts a paid-service request to transition.
func seedServiceRequest(t *testing.T, store *db.Store, id string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO service_requests
		   (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		id, "svc-1", "peer-1", "{}", "pending", 10.0, "USDC", "0xrecipient", "2030-01-01 00:00:00"); err != nil {
		t.Fatalf("seed service request: %v", err)
	}
}

func paymentTxHash(t *testing.T, store *db.Store, id string) string {
	t.Helper()
	var hash *string
	if err := store.QueryRowContext(context.Background(),
		`SELECT payment_tx_hash FROM service_requests WHERE id = ?`, id).Scan(&hash); err != nil {
		t.Fatalf("read payment_tx_hash: %v", err)
	}
	if hash == nil {
		return ""
	}
	return *hash
}

// TestTransitionServiceTask_RecordsThePaymentTxHash: the tx hash is the ONLY durable evidence
// that a counterparty actually paid. If the write does not persist it, the payment cannot be
// proven later.
func TestTransitionServiceTask_RecordsThePaymentTxHash(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequest(t, store, "req-1")

	result, err := TransitionServiceTask(context.Background(), store, "req-1", "payment_verified",
		ServiceTaskTransition{PaymentTxHash: "0xdeadbeef"})
	if err != nil {
		t.Fatalf("transition: %v", err)
	}
	if result["payment_tx_hash"] != "0xdeadbeef" {
		t.Errorf("transition must report the recorded hash, got %v", result)
	}
	if got := paymentTxHash(t, store, "req-1"); got != "0xdeadbeef" {
		t.Errorf("payment tx hash must be PERSISTED, got %q", got)
	}
}

// TestTransitionServiceTask_LaterTransitionDoesNotEraseTheTxHash pins the money-safety invariant
// encoded in the SQL (payment_tx_hash = CASE WHEN ? != '' THEN ? ELSE payment_tx_hash END).
//
// WHY it matters: a task moves through several states after payment (verified -> fulfilling ->
// complete), and those later transitions carry no hash. If an empty hash overwrote the column,
// the record of a REAL payment would be destroyed by ordinary progress -- the counterparty paid
// and we would have no evidence. This is the single most consequential behaviour in the file.
func TestTransitionServiceTask_LaterTransitionDoesNotEraseTheTxHash(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequest(t, store, "req-2")

	if _, err := TransitionServiceTask(context.Background(), store, "req-2", "payment_verified",
		ServiceTaskTransition{PaymentTxHash: "0xpaid"}); err != nil {
		t.Fatalf("record payment: %v", err)
	}

	// Ordinary progress, carrying no hash.
	if _, err := TransitionServiceTask(context.Background(), store, "req-2", "fulfilling"); err != nil {
		t.Fatalf("progress transition: %v", err)
	}
	if got := paymentTxHash(t, store, "req-2"); got != "0xpaid" {
		t.Fatalf("a later transition must NOT erase the recorded payment: got %q, want 0xpaid", got)
	}

	// Whitespace must be treated as absent too, not written as junk over real evidence.
	if _, err := TransitionServiceTask(context.Background(), store, "req-2", "complete",
		ServiceTaskTransition{PaymentTxHash: "   "}); err != nil {
		t.Fatalf("whitespace transition: %v", err)
	}
	if got := paymentTxHash(t, store, "req-2"); got != "0xpaid" {
		t.Fatalf("a whitespace hash must not overwrite real payment evidence: got %q", got)
	}
}

// TestTransitionServiceTask_UnknownIDFailsLoud: a money write that matches no row must ERROR.
// Returning success would tell the caller a payment was recorded when nothing was written --
// a silent failure on the money path, which is the worst place for one.
func TestTransitionServiceTask_UnknownIDFailsLoud(t *testing.T) {
	store := walletTestStore(t)

	_, err := TransitionServiceTask(context.Background(), store, "does-not-exist", "payment_verified",
		ServiceTaskTransition{PaymentTxHash: "0xghost"})
	if err == nil {
		t.Fatal("transitioning an unknown task must fail loudly, not report success")
	}
	if !errors.Is(err, db.ErrNoRowsAffected) {
		t.Errorf("expected ErrNoRowsAffected so callers can distinguish it, got %v", err)
	}
}

// TestTransitionServiceTask_RejectsIncompleteInput: id and status are what identify WHICH task
// moved and WHERE. A blank one must be refused rather than issuing an UPDATE whose predicate the
// caller did not mean.
func TestTransitionServiceTask_RejectsIncompleteInput(t *testing.T) {
	store := walletTestStore(t)
	ctx := context.Background()

	if _, err := TransitionServiceTask(ctx, store, "  ", "payment_verified"); err == nil {
		t.Error("empty id must be rejected")
	}
	if _, err := TransitionServiceTask(ctx, store, "req-x", "  "); err == nil {
		t.Error("empty status must be rejected")
	}
	if _, err := TransitionServiceTask(ctx, nil, "req-x", "payment_verified"); err == nil {
		t.Error("a nil store must be reported, not panic: the money path must never be silently unavailable")
	}
}
