package wallet

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	decredecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
)

// authSigFromHeader extracts the hex-encoded EIP-3009 signature from the
// `auth=` field of an x402 payment header (the value a 402 endpoint receives on
// the retry) and decodes it to the 65-byte r||s||v form.
func authSigFromHeader(t *testing.T, header string) []byte {
	t.Helper()
	const marker = "auth="
	idx := strings.Index(header, marker)
	if idx < 0 {
		t.Fatalf("payment header missing auth= field: %q", header)
	}
	hexSig := strings.TrimSpace(header[idx+len(marker):])
	sig, err := hex.DecodeString(hexSig)
	if err != nil {
		t.Fatalf("decode auth signature: %v", err)
	}
	if len(sig) != 65 {
		t.Fatalf("signature length = %d, want 65 (r||s||v)", len(sig))
	}
	return sig
}

// TestHandlePayment_Live_SignatureIsSettleable drives the real under-cap payment
// path end to end and proves the signature carried in the X-Payment header is a
// cryptographically valid EIP-3009 authorization over the correct EIP-712 digest
// — i.e. it verifies against the signing wallet's public key, so a facilitator
// would actually settle it.
//
// This is the money-safety crux of the x402-live blocker. Every existing test
// asserts the signature is 65 bytes with a valid v byte, but a structurally
// well-formed signature can still be mathematically invalid; such a payment is
// silently rejected at settle time (work done, no payment, or worse). Verifying
// (r,s) against the signer here is the staged-facilitator stand-in for the one
// step that is not CI-reproducible: a real on-chain settle pulling funds.
func TestHandlePayment_Live_SignatureIsSettleable(t *testing.T) {
	const chainID = 8453 // Base mainnet
	w, err := NewWallet(WalletConfig{ChainID: chainID})
	if err != nil {
		t.Fatal(err)
	}
	policy := NewTreasuryPolicy(TreasuryConfig{
		PerPaymentCap:       100,
		HourlyTransferLimit: 100,
		DailyTransferLimit:  100,
	})
	ledger := &fakeLedger{}
	h := NewX402HandlerGated(w, policy, ledger, nil)

	// Pin the nonce and deadline so the exact signed digest is reconstructible;
	// otherwise the handler injects a random nonce + now+5m deadline.
	nonceHex := strings.Repeat("ab", 32)
	reqs := PaymentRequirements{
		Amount:    0.50,
		Recipient: "0x000000000000000000000000000000000000dEaD",
		Token:     "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913", // USDC on Base
		ChainID:   chainID,
		Nonce:     nonceHex,
		Deadline:  1893456000,
	}
	body, _ := json.Marshal(reqs)

	header, err := h.HandlePayment(context.Background(), body)
	if err != nil {
		t.Fatalf("HandlePayment (under cap): %v", err)
	}
	sig := authSigFromHeader(t, header)

	// Reconstruct the authorization the handler signed, and its EIP-712 digest.
	nonce, _ := hex.DecodeString(nonceHex)
	auth := EIP3009Authorization{
		Token:       reqs.Token,
		From:        w.Address(),
		To:          reqs.Recipient,
		Value:       big.NewInt(500000), // 0.50 USDC at 6 decimals
		ValidAfter:  0,
		ValidBefore: reqs.Deadline,
		Nonce:       nonce,
		ChainID:     chainID,
	}
	digest, err := auth.Digest()
	if err != nil {
		t.Fatalf("reconstruct digest: %v", err)
	}

	// Facilitator-grade check: (r,s) must verify against the signer's public key
	// over the digest. If this fails, the on-chain settle would revert.
	var r, s secp256k1.ModNScalar
	if r.SetByteSlice(sig[:32]) || s.SetByteSlice(sig[32:64]) {
		t.Fatal("header signature r or s is not a valid scalar")
	}
	if !decredecdsa.NewSignature(&r, &s).Verify(digest, w.PrivateKey().PubKey()) {
		t.Fatal("header signature does not verify against signer pubkey — a facilitator would reject it (unsettleable, funds/work lost)")
	}

	// The authorized spend must be recorded at the exact amount, in cents.
	if len(ledger.recorded) != 1 || ledger.recorded[0] != 50 {
		t.Fatalf("expected 50 cents recorded at authorization, got %v", ledger.recorded)
	}
}

// TestHandlePayment_Gated_DailyBudgetRejects verifies the daily budget gate
// rejects (and does NOT record) a payment that is under the per-payment cap and
// under the hourly limit but would breach the trailing-day limit — closing the
// HandlePayment-level coverage gap (the daily gate was only unit-tested in
// isolation, while hourly/reserve/per-payment were tested through HandlePayment).
func TestHandlePayment_Gated_DailyBudgetRejects(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	policy := NewTreasuryPolicy(TreasuryConfig{
		PerPaymentCap:       100,
		HourlyTransferLimit: 100,
		DailyTransferLimit:  5.0,
	})
	ledger := &fakeLedger{sumCents: 499} // $4.99 spent: under hourly 100, $4.99+$0.50 > daily $5.00
	h := NewX402HandlerGated(w, policy, ledger, nil)
	body, _ := json.Marshal(PaymentRequirements{Amount: 0.50, Recipient: "0xabc", ChainID: 8453})

	_, err = h.HandlePayment(context.Background(), body)
	if err == nil || !strings.Contains(err.Error(), "daily limit") {
		t.Fatalf("expected daily-limit rejection, got %v", err)
	}
	if len(ledger.recorded) != 0 {
		t.Errorf("a rejected payment must not be recorded, got %v", ledger.recorded)
	}
}
