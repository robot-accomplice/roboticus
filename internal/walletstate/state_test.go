package walletstate

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/wallet"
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
// validProof is payment evidence that matches the quote seeded by
// seedServiceRequestWithStatus: 10 USDC to 0xrecipient.
// chainConfirms is a PaymentVerifier that confirms every transfer it is asked about, so a test of
// the claim checks tests those checks and not the chain. The chain checks have their own tests.
type chainConfirms struct{}

func (chainConfirms) VerifyUSDCTransfer(_ context.Context, txHash, recipient string, baseUnits int64) (wallet.VerifiedTransfer, error) {
	return wallet.VerifiedTransfer{TxHash: txHash, To: recipient, BaseUnits: baseUnits, Confirmations: 3}, nil
}

func validProof(txHash string) ServiceTaskTransition {
	return ServiceTaskTransition{PaymentTxHash: txHash, PaidAmount: 10, PaidRecipient: "0xrecipient"}
}

func TestTransitionServiceTask_RecordsThePaymentTxHash(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req-1", StatusQuoted)

	result, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-1", StatusPaymentVerified, validProof("0xdeadbeef"))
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

func TestTransitionServiceTask_LaterTransitionDoesNotEraseTheTxHash(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req-2", StatusQuoted)

	if _, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-2", StatusPaymentVerified, validProof("0xpaid")); err != nil {
		t.Fatalf("record payment: %v", err)
	}

	// Ordinary progress, carrying no hash.
	if _, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-2", StatusInProgress); err != nil {
		t.Fatalf("progress transition: %v", err)
	}
	if got := paymentTxHash(t, store, "req-2"); got != "0xpaid" {
		t.Fatalf("a later transition must NOT erase the recorded payment: got %q, want 0xpaid", got)
	}

	// Whitespace must be treated as absent too, not written as junk over real evidence.
	if _, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req-2", StatusFulfilled,
		ServiceTaskTransition{PaymentTxHash: "   "}); err != nil {
		t.Fatalf("whitespace transition: %v", err)
	}
	if got := paymentTxHash(t, store, "req-2"); got != "0xpaid" {
		t.Fatalf("a whitespace hash must not overwrite real payment evidence: got %q", got)
	}
}

func TestTransitionServiceTask_UnknownIDFailsLoud(t *testing.T) {
	store := walletTestStore(t)

	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "does-not-exist", "payment_verified",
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

	if _, err := TransitionServiceTask(ctx, store, chainConfirms{}, "  ", "payment_verified"); err == nil {
		t.Error("empty id must be rejected")
	}
	if _, err := TransitionServiceTask(ctx, store, chainConfirms{}, "req-x", "  "); err == nil {
		t.Error("empty status must be rejected")
	}
	if _, err := TransitionServiceTask(ctx, nil, chainConfirms{}, "req-x", "payment_verified"); err == nil {
		t.Error("a nil store must be reported, not panic: the money path must never be silently unavailable")
	}
}
