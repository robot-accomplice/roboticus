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

// fakePassStore is a minimal PassphraseStore for exercising ImportSelfCustodyKey
// without a real encrypted keystore.
type fakePassStore struct {
	m     map[string]string
	saved bool
}

func (f *fakePassStore) GetOrEmpty(name string) string { return f.m[name] }
func (f *fakePassStore) Set(name, value string) error {
	if f.m == nil {
		f.m = map[string]string{}
	}
	f.m[name] = value
	return nil
}
func (f *fakePassStore) Save() error { f.saved = true; return nil }

// TestImportSelfCustodyKey_GeneratesAndPersistsPassphrase asserts that when the
// keystore has no wallet passphrase yet, the shared self-custody flow generates one,
// persists it, and the imported wallet loads back with that same persisted
// passphrase — the contract the dashboard BYO import and the CLI both rely on.
func TestImportSelfCustodyKey_GeneratesAndPersistsPassphrase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wallet.key")
	ks := &fakePassStore{m: map[string]string{}}

	w, err := ImportSelfCustodyKey(ks, WalletConfig{Path: path, ChainID: 8453}, "0x"+strings.Repeat("11", 32))
	if err != nil {
		t.Fatalf("ImportSelfCustodyKey: %v", err)
	}
	if w.Address() == "" {
		t.Fatal("expected a derived address")
	}
	if ks.m["wallet_passphrase"] == "" {
		t.Fatal("expected a generated wallet_passphrase persisted in the keystore")
	}
	if !ks.saved {
		t.Fatal("expected keystore Save() after generating a passphrase")
	}
	loaded, err := NewWallet(WalletConfig{Path: path, ChainID: 8453, Passphrase: ks.m["wallet_passphrase"]})
	if err != nil {
		t.Fatalf("reload with persisted passphrase: %v", err)
	}
	if loaded.Address() != w.Address() {
		t.Errorf("reload addr %s != imported %s", loaded.Address(), w.Address())
	}
}

// TestImportSelfCustodyKey_ReusesExistingPassphrase asserts an existing wallet
// passphrase is reused (not regenerated/overwritten), so prior wallets stay loadable.
func TestImportSelfCustodyKey_ReusesExistingPassphrase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wallet.key")
	ks := &fakePassStore{m: map[string]string{"wallet_passphrase": "existing-pass"}}

	if _, err := ImportSelfCustodyKey(ks, WalletConfig{Path: path, ChainID: 8453}, strings.Repeat("11", 32)); err != nil {
		t.Fatalf("import: %v", err)
	}
	if ks.saved {
		t.Fatal("should not re-save the keystore when a passphrase already exists")
	}
	if ks.m["wallet_passphrase"] != "existing-pass" {
		t.Fatal("existing passphrase must not be overwritten")
	}
}

// TestImportSelfCustodyKey_NilKeystore asserts the flow fails loud without a keystore.
func TestImportSelfCustodyKey_NilKeystore(t *testing.T) {
	if _, err := ImportSelfCustodyKey(nil, WalletConfig{Path: filepath.Join(t.TempDir(), "w"), ChainID: 8453}, strings.Repeat("11", 32)); err == nil {
		t.Fatal("expected error with nil keystore")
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
