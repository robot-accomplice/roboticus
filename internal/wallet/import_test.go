package wallet

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestImportPrivateKey_RoundTrip verifies the self-custody import contract: a
// user-supplied key is saved encrypted, and loading it back (the normal
// load/sign path the x402 signer uses) yields the SAME address — so the agent
// signs from the user's own wallet, not a generated one.
func TestImportPrivateKey_RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wallet.key")
	cfg := WalletConfig{Path: path, Passphrase: "test-pass", ChainID: 8453}

	w, err := ImportPrivateKey(cfg, "0x"+strings.Repeat("11", 32))
	if err != nil {
		t.Fatalf("ImportPrivateKey: %v", err)
	}
	if w.Address() == "" {
		t.Fatal("expected a derived address")
	}

	loaded, err := NewWallet(cfg)
	if err != nil {
		t.Fatalf("NewWallet load: %v", err)
	}
	if loaded.Address() != w.Address() {
		t.Errorf("loaded address %s != imported %s", loaded.Address(), w.Address())
	}
}

// TestImportPrivateKey_RefusesOverwrite verifies a fund-safety guard: importing
// over an existing wallet is refused, so a user's existing key is never silently
// orphaned.
func TestImportPrivateKey_RefusesOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wallet.key")
	cfg := WalletConfig{Path: path, Passphrase: "p", ChainID: 8453}

	if _, err := ImportPrivateKey(cfg, strings.Repeat("22", 32)); err != nil {
		t.Fatalf("first import: %v", err)
	}
	if _, err := ImportPrivateKey(cfg, strings.Repeat("33", 32)); err == nil {
		t.Fatal("expected refusal to overwrite an existing wallet")
	}
}

// TestImportPrivateKey_RejectsBadKey verifies non-hex and wrong-length keys are
// rejected loudly rather than producing a junk wallet.
func TestImportPrivateKey_RejectsBadKey(t *testing.T) {
	cfg := WalletConfig{Passphrase: "p"}
	if _, err := ImportPrivateKey(cfg, "not-hex-zz"); err == nil {
		t.Error("expected error for non-hex key")
	}
	if _, err := ImportPrivateKey(cfg, "1234"); err == nil {
		t.Error("expected error for short key")
	}
	if _, err := ImportPrivateKey(WalletConfig{}, strings.Repeat("11", 32)); err == nil {
		t.Error("expected error when no passphrase is configured")
	}
}
