package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// wallet.go — loadOrGenerate, generateAndSave, encrypt/decrypt, RPC methods
// ---------------------------------------------------------------------------

func TestNewWallet_DefaultChainID(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if w.ChainID() != DefaultChainID {
		t.Errorf("ChainID = %d, want %d", w.ChainID(), DefaultChainID)
	}
}

func TestNewWallet_CustomChainID(t *testing.T) {
	w, err := NewWallet(WalletConfig{ChainID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if w.ChainID() != 1 {
		t.Errorf("ChainID = %d, want 1", w.ChainID())
	}
}

func TestNewWallet_PassphraseFromConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.enc")

	// Passphrase must be provided explicitly (from keystore) — env vars no longer work.
	w, err := NewWallet(WalletConfig{Path: path, Passphrase: "test-secret-123"})
	if err != nil {
		t.Fatal(err)
	}
	if w.Address() == "" {
		t.Fatal("expected non-empty address")
	}

	// File should have been written.
	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Fatal("wallet file was not created")
	}
}

func TestWallet_GenerateAndSave_ThenLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.enc")
	passphrase := "my-secure-pass"

	// Generate and save.
	w1, err := NewWallet(WalletConfig{
		Path:       path,
		ChainID:    1,
		Passphrase: passphrase,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	addr1 := w1.Address()

	// Reload from file.
	w2, err := NewWallet(WalletConfig{
		Path:       path,
		ChainID:    1,
		Passphrase: passphrase,
	})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}

	if w2.Address() != addr1 {
		t.Errorf("reloaded address %q != original %q", w2.Address(), addr1)
	}
}

func TestWallet_LoadOrGenerate_WrongPassphrase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.enc")

	// Generate with passphrase.
	_, err := NewWallet(WalletConfig{
		Path:       path,
		Passphrase: "correct-pass",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Try loading with wrong passphrase.
	_, err = NewWallet(WalletConfig{
		Path:       path,
		Passphrase: "wrong-pass",
	})
	if err == nil {
		t.Fatal("expected error for wrong passphrase")
	}
	if !strings.Contains(err.Error(), "cannot decrypt") {
		t.Errorf("error = %q, want 'cannot decrypt'", err)
	}
}

func TestWallet_LoadOrGenerate_NoPassphrase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.enc")

	// Create an encrypted wallet first.
	_, err := NewWallet(WalletConfig{
		Path:       path,
		Passphrase: "some-pass",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Try loading without passphrase.
	_, err = NewWallet(WalletConfig{Path: path})
	if err == nil {
		t.Fatal("expected error without passphrase")
	}
	if !strings.Contains(err.Error(), "passphrase required") {
		t.Errorf("error = %q, want 'passphrase required'", err)
	}
}

func TestWallet_GenerateAndSave_NoPassphrase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.enc")

	_, err := NewWallet(WalletConfig{Path: path})
	if err == nil {
		t.Fatal("expected error when saving without passphrase")
	}
	if !strings.Contains(err.Error(), "passphrase required") {
		t.Errorf("error = %q, want 'passphrase required'", err)
	}
}

func TestWallet_LoadOrGenerate_UnreadableFile(t *testing.T) {
	dir := t.TempDir()
	// Create a directory where we expect a file -- ReadFile will fail.
	path := filepath.Join(dir, "subdir")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}

	_, err := NewWallet(WalletConfig{Path: path, Passphrase: "x"})
	if err == nil {
		t.Fatal("expected error for unreadable file")
	}
	if !strings.Contains(err.Error(), "wallet load") {
		t.Errorf("error = %q, want 'wallet load'", err)
	}
}

func TestWallet_Decrypt_TooShort(t *testing.T) {
	w := &Wallet{cfg: WalletConfig{Passphrase: "x"}}
	err := w.decrypt(make([]byte, 10)) // shorter than 28 minimum
	if err == nil {
		t.Fatal("expected error for short data")
	}
	if !strings.Contains(err.Error(), "too short") {
		t.Errorf("error = %q, want 'too short'", err)
	}
}

func TestWallet_EncryptDecrypt_Roundtrip(t *testing.T) {
	w := &Wallet{cfg: WalletConfig{Passphrase: "roundtrip-test"}}
	plaintext := []byte("secret-key-bytes-32-chars-long!!")

	encrypted, err := w.encrypt(plaintext)
	if err != nil {
		t.Fatal(err)
	}

	// Create fresh wallet to decrypt.
	w2 := &Wallet{cfg: WalletConfig{Passphrase: "roundtrip-test"}}
	err = w2.decrypt(encrypted)
	if err != nil {
		t.Fatal(err)
	}

	// The decrypted wallet should have loaded a key from the bytes.
	if w2.privateKey == nil {
		t.Fatal("private key not loaded after decrypt")
	}
}

// ---------------------------------------------------------------------------
// wallet.go — GenerateAndSave with unwritable path
// ---------------------------------------------------------------------------

func TestWallet_GenerateAndSave_UnwritablePath(t *testing.T) {
	// Path to a non-existent deeply nested directory.
	path := filepath.Join(t.TempDir(), "no", "such", "dir", "wallet.enc")
	_, err := NewWallet(WalletConfig{
		Path:       path,
		Passphrase: "test",
	})
	if err == nil {
		t.Fatal("expected error for unwritable path")
	}
	if !strings.Contains(err.Error(), "wallet save") {
		t.Errorf("error = %q, want 'wallet save'", err)
	}
}

// TestSendTransaction_RollsBackNonceOnSendFailure guards the wallet-liveness fix
// (code-audit M1): a broadcast failure must roll back the optimistically
// allocated pending nonce, or the local counter drifts permanently ahead of
// chain and every later tx signs a future nonce that never mines.
func TestSendTransaction_RollsBackNonceOnSendFailure(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		switch method {
		case "eth_getTransactionCount":
			return "0x5", nil // chain pending nonce = 5
		case "eth_gasPrice", "eth_maxPriorityFeePerGas":
			return "0x1", nil
		case "eth_sendRawTransaction":
			return nil, fmt.Errorf("simulated transient RPC failure")
		}
		return "0x1", nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL, ChainID: 1})
	to := "0x000000000000000000000000000000000000dEaD"
	params := TxParams{GasLimit: 21000, MaxFeePerGas: big.NewInt(2), MaxPriorityFeePerGas: big.NewInt(1)}

	if _, err := w.SendTransactionWithParamsContext(context.Background(), to, big.NewInt(1), nil, params); err == nil {
		t.Fatal("expected send to fail")
	}
	if w.nextPendingNonce != 5 {
		t.Fatalf("nonce not rolled back: nextPendingNonce = %d, want 5 (the failed broadcast must not advance the counter)", w.nextPendingNonce)
	}

	// A second send must reuse nonce 5, not skip to 6 (the gap bug).
	if _, err := w.SendTransactionWithParamsContext(context.Background(), to, big.NewInt(1), nil, params); err == nil {
		t.Fatal("expected second send to fail")
	}
	if w.nextPendingNonce != 5 {
		t.Fatalf("second failed send left a nonce gap: nextPendingNonce = %d, want 5", w.nextPendingNonce)
	}
}
