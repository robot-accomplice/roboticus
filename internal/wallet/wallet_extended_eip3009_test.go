package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"math/big"
	"testing"
)

// ---------------------------------------------------------------------------
// eip3009.go — NonceHex, Digest edge cases
// ---------------------------------------------------------------------------

func TestEIP3009_NonceHex(t *testing.T) {
	auth := sampleEIP3009Authorization()
	hexStr, err := auth.NonceHex()
	if err != nil {
		t.Fatal(err)
	}
	if len(hexStr) != 64 { // 32 bytes = 64 hex chars
		t.Errorf("nonce hex length = %d, want 64", len(hexStr))
	}
}

func TestEIP3009_NonceHex_Empty(t *testing.T) {
	auth := EIP3009Authorization{
		Token:       "0xtoken",
		From:        "0xfrom",
		To:          "0xto",
		Value:       big.NewInt(100),
		ValidBefore: 9999999999,
		ChainID:     1,
	}
	// An empty nonce must be REJECTED, not defaulted to zeros: a zero nonce
	// defeats EIP-3009 replay protection (security fix).
	if _, err := auth.NonceHex(); err == nil {
		t.Fatal("empty nonce must error, not normalize to zeros")
	}
}

func TestEIP3009_NonceHex_InvalidLength(t *testing.T) {
	auth := EIP3009Authorization{Nonce: []byte{1, 2, 3}}
	_, err := auth.NonceHex()
	if err == nil {
		t.Fatal("expected error for bad nonce length")
	}
}

func TestEIP3009_Digest_NilValue(t *testing.T) {
	auth := EIP3009Authorization{
		Token:       "0xtoken",
		From:        "0xfrom",
		To:          "0xto",
		Value:       nil,
		ValidBefore: 9999999999,
		ChainID:     1,
	}
	_, err := auth.Digest()
	if err == nil {
		t.Fatal("expected error for nil value")
	}
}

func TestEIP3009_Digest_ZeroChainID(t *testing.T) {
	auth := EIP3009Authorization{
		Token:       "0xtoken",
		From:        "0xfrom",
		To:          "0xto",
		Value:       big.NewInt(100),
		ValidBefore: 9999999999,
		ChainID:     0,
	}
	_, err := auth.Digest()
	if err == nil {
		t.Fatal("expected error for zero chain ID")
	}
}

func TestSignEIP3009_NilPrivateKey(t *testing.T) {
	w := &Wallet{}
	auth := sampleEIP3009Authorization()
	_, err := w.SignEIP3009TransferWithAuthorization(auth)
	if err == nil {
		t.Fatal("expected error with nil private key")
	}
}

func TestSignEIP3009_DefaultsFromWallet(t *testing.T) {
	w, _ := NewWallet(WalletConfig{ChainID: 42})
	auth := EIP3009Authorization{
		Token:       "0xtoken",
		To:          "0xrecipient",
		Value:       big.NewInt(100),
		ValidBefore: 9999999999,
		Nonce:       make([]byte, 32),
		// From and ChainID left empty — should be filled from wallet.
	}
	sig, err := w.SignEIP3009TransferWithAuthorization(auth)
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != 65 {
		t.Errorf("sig length = %d, want 65", len(sig))
	}
}
