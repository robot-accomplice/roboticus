package wallet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"

	"github.com/spf13/viper"
)

func TestWalletCmd_DoesNotUseWalletAPILoopback(t *testing.T) {
	src, err := os.ReadFile("wallet_cmd.go")
	if err != nil {
		t.Fatalf("read wallet_cmd.go: %v", err)
	}
	for _, banned := range []string{
		`APIGet("/api/wallet`,
		`APIPost("/api/wallet`,
		`APIDelete("/api/wallet`,
	} {
		if strings.Contains(string(src), banned) {
			t.Fatalf("wallet command still contains API loopback %q", banned)
		}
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
	old := viper.GetString("database.path")
	viper.Set("database.path", dbPath)
	t.Cleanup(func() {
		viper.Set("database.path", old)
	})
}
