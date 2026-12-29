package wallet

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// fakeLedger is a test SpendLedger: SumSince returns a fixed total; RecordPayment
// captures what was recorded so tests can assert a rejected payment is NOT
// recorded and a successful one IS.
type fakeLedger struct {
	sumCents int64
	recorded []int64
}

func (f *fakeLedger) RecordPayment(_ context.Context, amountCents int64, _ string) error {
	f.recorded = append(f.recorded, amountCents)
	return nil
}

func (f *fakeLedger) SumSince(_ context.Context, _ time.Time) (int64, error) {
	return f.sumCents, nil
}

func TestParsePaymentRequirements_Valid(t *testing.T) {
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    0.50,
		Recipient: "0x1234567890abcdef1234567890abcdef12345678",
		ChainID:   8453,
	})
	h := NewX402Handler()
	reqs, err := h.ParsePaymentRequirements(body)
	if err != nil {
		t.Fatal(err)
	}
	if reqs.Amount != 0.50 {
		t.Errorf("amount = %f, want 0.50", reqs.Amount)
	}
	if reqs.Recipient == "" {
		t.Error("recipient should not be empty")
	}
}

func TestParsePaymentRequirements_InvalidJSON(t *testing.T) {
	h := NewX402Handler()
	_, err := h.ParsePaymentRequirements([]byte("not json"))
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestParsePaymentRequirements_ZeroAmount(t *testing.T) {
	body, _ := json.Marshal(PaymentRequirements{Amount: 0, Recipient: "0x123"})
	h := NewX402Handler()
	_, err := h.ParsePaymentRequirements(body)
	if err == nil {
		t.Error("expected error for zero amount")
	}
}

func TestParsePaymentRequirements_MissingRecipient(t *testing.T) {
	body, _ := json.Marshal(PaymentRequirements{Amount: 1.0})
	h := NewX402Handler()
	_, err := h.ParsePaymentRequirements(body)
	if err == nil {
		t.Error("expected error for missing recipient")
	}
}

func TestBuildPaymentHeader(t *testing.T) {
	h := NewX402Handler()
	header := h.BuildPaymentHeader(1.5, "0xrecipient", "0xsignature")
	if header == "" {
		t.Fatal("header should not be empty")
	}
	// Check format: "x402 amount=... recipient=... auth=..."
	if len(header) < 10 {
		t.Errorf("header too short: %q", header)
	}
}

func TestHandle402_WithWallet(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    0.01,
		Recipient: "0x1234567890abcdef1234567890abcdef12345678",
		ChainID:   8453,
	})
	h := NewX402Handler()
	header, err := h.Handle402(body, w)
	if err != nil {
		t.Fatal(err)
	}
	if header == "" {
		t.Error("header should not be empty")
	}
}

func TestHandlePayment_Success(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    0.50,
		Recipient: "0x1234567890abcdef1234567890abcdef12345678",
		ChainID:   8453,
	})
	h := NewX402HandlerWithWallet(w)
	header, err := h.HandlePayment(context.Background(), body)
	if err != nil {
		t.Fatalf("HandlePayment: %v", err)
	}
	if header == "" {
		t.Error("expected non-empty payment header")
	}
}

func TestHandlePayment_ExceedsMaxAmount(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    5.00, // exceeds the default $1.00 per-payment cap
		Recipient: "0x1234567890abcdef1234567890abcdef12345678",
		ChainID:   8453,
	})
	h := NewX402HandlerWithWallet(w)
	_, err = h.HandlePayment(context.Background(), body)
	if err == nil {
		t.Fatal("expected error for amount exceeding the per-payment cap")
	}
	if !strings.Contains(err.Error(), "exceeds cap") {
		t.Errorf("error = %q, want per-payment cap message", err)
	}
}

func TestHandlePayment_NoWallet(t *testing.T) {
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    0.10,
		Recipient: "0x1234567890abcdef1234567890abcdef12345678",
		ChainID:   8453,
	})
	h := NewX402Handler() // no wallet
	_, err := h.HandlePayment(context.Background(), body)
	if err == nil {
		t.Fatal("expected error when no wallet configured")
	}
	if !strings.Contains(err.Error(), "no wallet") {
		t.Errorf("error = %q, want 'no wallet' message", err)
	}
}

func TestHandlePayment_ExactMaxAmount(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    1.00, // exactly at limit -- should succeed
		Recipient: "0x1234567890abcdef1234567890abcdef12345678",
		ChainID:   8453,
	})
	h := NewX402HandlerWithWallet(w)
	header, err := h.HandlePayment(context.Background(), body)
	if err != nil {
		t.Fatalf("HandlePayment at exact limit: %v", err)
	}
	if header == "" {
		t.Error("expected non-empty payment header")
	}
}

func TestSignDigest_Structure(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	digest := make([]byte, 32)
	for i := range digest {
		digest[i] = byte(i)
	}
	sig, err := signDigest(w.PrivateKey(), digest)
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != 65 {
		t.Fatalf("signature length = %d, want 65", len(sig))
	}
	// v should be 27 or 28.
	v := sig[64]
	if v != 27 && v != 28 {
		t.Errorf("v = %d, want 27 or 28", v)
	}
}

func TestSignDigest_Deterministic(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	digest := make([]byte, 32)
	for i := range digest {
		digest[i] = byte(i + 1)
	}
	sig1, _ := signDigest(w.PrivateKey(), digest)
	sig2, _ := signDigest(w.PrivateKey(), digest)
	// RFC 6979 is deterministic — same key + same digest = same signature.
	for i := range sig1 {
		if sig1[i] != sig2[i] {
			t.Fatalf("signature not deterministic at byte %d", i)
		}
	}
}

func TestEIP712DomainSeparator_Deterministic(t *testing.T) {
	d1 := eip712DomainSeparator("0xtoken", 8453)
	d2 := eip712DomainSeparator("0xtoken", 8453)
	if len(d1) != 32 {
		t.Fatalf("domain separator length = %d, want 32", len(d1))
	}
	for i := range d1 {
		if d1[i] != d2[i] {
			t.Fatal("domain separator not deterministic")
		}
	}
}

// TestHandlePayment_Gated_HourlyBudgetRejects verifies the hourly budget gate
// uses the spend ledger and rejects (and does NOT record) a payment that would
// breach the trailing-hour limit, even though it's under the per-payment cap.
func TestHandlePayment_Gated_HourlyBudgetRejects(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	policy := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 100, HourlyTransferLimit: 5.0})
	ledger := &fakeLedger{sumCents: 499} // $4.99 already spent this hour
	h := NewX402HandlerGated(w, policy, ledger, nil)
	body, _ := json.Marshal(PaymentRequirements{Amount: 0.50, Recipient: "0xabc", ChainID: 8453})
	_, err = h.HandlePayment(context.Background(), body)
	if err == nil || !strings.Contains(err.Error(), "hourly limit") {
		t.Fatalf("expected hourly-limit rejection, got %v", err)
	}
	if len(ledger.recorded) != 0 {
		t.Errorf("a rejected payment must not be recorded, got %v", ledger.recorded)
	}
}

// TestHandlePayment_Gated_RecordsAuthorizedSpend verifies a successful payment is
// recorded to the ledger at authorization (conservative accounting), in cents.
func TestHandlePayment_Gated_RecordsAuthorizedSpend(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	policy := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 100, HourlyTransferLimit: 100})
	ledger := &fakeLedger{sumCents: 0}
	h := NewX402HandlerGated(w, policy, ledger, nil)
	body, _ := json.Marshal(PaymentRequirements{Amount: 0.50, Recipient: "0xabc", ChainID: 8453})
	if _, err := h.HandlePayment(context.Background(), body); err != nil {
		t.Fatalf("HandlePayment: %v", err)
	}
	if len(ledger.recorded) != 1 || ledger.recorded[0] != 50 {
		t.Errorf("expected 50 cents recorded at authorization, got %v", ledger.recorded)
	}
}

// TestHandlePayment_Gated_ReserveFloor verifies the minimum-reserve gate uses the
// balance accessor and rejects a payment that would drop the balance below the
// floor.
func TestHandlePayment_Gated_ReserveFloor(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	policy := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 100, MinimumReserve: 10.0})
	// Balance $10.20, payment $0.50 → post-balance $9.70 < $10 reserve → reject.
	bal := func(_ context.Context) (Money, error) { return MoneyFromCents(1020), nil }
	h := NewX402HandlerGated(w, policy, nil, bal)
	body, _ := json.Marshal(PaymentRequirements{Amount: 0.50, Recipient: "0xabc", ChainID: 8453})
	_, err = h.HandlePayment(context.Background(), body)
	if err == nil || !strings.Contains(err.Error(), "reserve") {
		t.Fatalf("expected reserve-floor rejection, got %v", err)
	}
}

// TestHandlePayment_CancelledContextAborts verifies that a cancelled caller context
// stops x402 payment authorization before checking balance or recording spend.
func TestHandlePayment_CancelledContextAborts(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	policy := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 100, MinimumReserve: 1.0})
	ledger := &fakeLedger{sumCents: 0}
	balanceCalled := false
	bal := func(_ context.Context) (Money, error) {
		balanceCalled = true
		return MoneyFromCents(10000), nil
	}
	h := NewX402HandlerGated(w, policy, ledger, bal)
	body, _ := json.Marshal(PaymentRequirements{Amount: 0.50, Recipient: "0xabc", ChainID: 8453})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.HandlePayment(ctx, body); err == nil {
		t.Fatal("expected cancelled context to abort HandlePayment")
	}
	if balanceCalled {
		t.Error("balance RPC should not be called when caller context is already cancelled")
	}
	if len(ledger.recorded) != 0 {
		t.Errorf("cancelled payment must not record spend, got %v", ledger.recorded)
	}
}

// TestHandlePayment_PropagatesCallerContext verifies that the caller's context
// reaches the balance accessor rather than being replaced with context.Background.
func TestHandlePayment_PropagatesCallerContext(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	type ctxKey struct{}
	wantVal := "turn-ctx-431"
	ctx := context.WithValue(context.Background(), ctxKey{}, wantVal)

	var gotVal any
	bal := func(c context.Context) (Money, error) {
		gotVal = c.Value(ctxKey{})
		return MoneyFromCents(10000), nil
	}
	policy := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 100, MinimumReserve: 1.0})
	h := NewX402HandlerGated(w, policy, nil, bal)
	body, _ := json.Marshal(PaymentRequirements{Amount: 0.50, Recipient: "0xabc", ChainID: 8453})
	if _, err := h.HandlePayment(ctx, body); err != nil {
		t.Fatalf("HandlePayment: %v", err)
	}
	if gotVal != wantVal {
		t.Errorf("balance accessor saw context value %v, want %q", gotVal, wantVal)
	}
}
