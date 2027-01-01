package wallet

import (
	"net/http"
	"path/filepath"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/db"
)

func TestWalletCmd_DoesNotUseWalletAPILoopback(t *testing.T) {
	dbPath := prepareWalletDB(t)
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	_, _ = store.ExecContext(t.Context(), `INSERT INTO identity (key, value) VALUES ('wallet_address', '0xLOOPBACK')`)
	_ = store.Close()

	callCount := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		http.Error(w, "forbidden API loopback", http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := walletBalanceCmd.RunE(walletBalanceCmd, nil); err != nil {
		t.Fatalf("wallet balance local path: %v", err)
	}
	if err := walletAddressCmd.RunE(walletAddressCmd, nil); err != nil {
		t.Fatalf("wallet address local path: %v", err)
	}
	if callCount != 0 {
		t.Fatalf("wallet commands must not call API loopback; got %d call(s)", callCount)
	}
}

func TestWalletBalanceCmd_LocalStore(t *testing.T) {
	dbPath := prepareWalletDB(t)
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	_, err = store.ExecContext(t.Context(), `
		INSERT INTO wallet_balances (symbol, name, balance, contract, decimals, is_native, updated_at)
		VALUES ('USDC', 'USD Coin', 12.5, '0xToken', 6, false, datetime('now'))`)
	if err != nil {
		t.Fatalf("insert wallet balance: %v", err)
	}
	_ = store.Close()

	err = walletBalanceCmd.RunE(walletBalanceCmd, nil)
	if err != nil {
		t.Fatalf("wallet balance: %v", err)
	}
}

func TestWalletAddressCmd_LocalStore(t *testing.T) {
	dbPath := prepareWalletDB(t)
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	_, err = store.ExecContext(t.Context(), `INSERT INTO identity (key, value) VALUES ('wallet_address', '0xABC123')`)
	if err != nil {
		t.Fatalf("insert wallet address: %v", err)
	}
	_ = store.Close()

	err = walletAddressCmd.RunE(walletAddressCmd, nil)
	if err != nil {
		t.Fatalf("wallet address: %v", err)
	}
}

func TestWalletBalanceCmd_MissingStoreReturnsEmpty(t *testing.T) {
	configureWalletDB(t, filepath.Join(t.TempDir(), "missing.db"))
	if err := walletBalanceCmd.RunE(walletBalanceCmd, nil); err != nil {
		t.Fatalf("wallet balance with missing db: %v", err)
	}
}

func prepareWalletDB(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "wallet.db")
	configureWalletDB(t, dbPath)
	return dbPath
}

func configureWalletDB(t *testing.T, dbPath string) {
	t.Helper()
	testhelp.SetViper(t, "database.path", dbPath)
}
