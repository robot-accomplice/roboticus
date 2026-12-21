package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// x402.go — Handle402 edge cases
// ---------------------------------------------------------------------------

func TestHandle402_NilPrivateKey(t *testing.T) {
	w := &Wallet{address: "0xtest"}
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    0.01,
		Recipient: "0xrecipient",
		ChainID:   1,
	})
	h := NewX402Handler()
	_, err := h.Handle402(body, w)
	if err == nil {
		t.Fatal("expected error with nil private key")
	}
}

func TestHandlePayment_InvalidJSON(t *testing.T) {
	h := NewX402HandlerWithWallet(nil)
	_, err := h.HandlePayment(context.Background(), []byte("bad json"))
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestHandle402_WithNonce(t *testing.T) {
	w, _ := NewWallet(WalletConfig{})
	nonce := hex.EncodeToString(make([]byte, 32))
	body, _ := json.Marshal(PaymentRequirements{
		Amount:    0.01,
		Recipient: "0x1234567890abcdef1234567890abcdef12345678",
		ChainID:   8453,
		Nonce:     nonce,
	})
	h := NewX402Handler()
	header, err := h.Handle402(body, w)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(header, "x402 ") {
		t.Errorf("header = %q, want x402 prefix", header)
	}
}

// ---------------------------------------------------------------------------
// RLP — edge cases for unknown types
// ---------------------------------------------------------------------------

func TestRLPEncodeItem_UnknownType(t *testing.T) {
	// Unknown types should encode as empty bytes (0x80).
	got := rlpEncodeItem("a string type")
	if len(got) != 1 || got[0] != 0x80 {
		t.Errorf("unknown type: got %x, want 80", got)
	}
}

func TestRLPEncodeItem_NilBigInt(t *testing.T) {
	var n *big.Int
	got := rlpEncodeItem(n)
	if len(got) != 1 || got[0] != 0x80 {
		t.Errorf("nil big.Int: got %x, want 80", got)
	}
}
