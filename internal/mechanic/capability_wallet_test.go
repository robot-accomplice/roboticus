package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// The money path is where a silent failure costs most. All three wallet checks read state the
// system already writes down, so none of them touches the network: whether the RPC endpoint
// ANSWERS is not asked, but whether it has answered — the thing the operator actually needs — is
// already recorded in wallet_balances.

func walletFixture(t *testing.T, walletPath string, pollSeconds int, rpcURL string) (*core.Config, *db.Store) {
	t.Helper()
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Wallet.Path = walletPath
	cfg.Wallet.BalancePollSeconds = pollSeconds
	cfg.Wallet.RPCURL = rpcURL
	if _, err := store.ExecContext(context.Background(),
		`CREATE TABLE IF NOT EXISTS wallet_balances (
			symbol TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', balance REAL NOT NULL DEFAULT 0.0,
			contract TEXT NOT NULL DEFAULT '', decimals INTEGER NOT NULL DEFAULT 18,
			is_native INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL DEFAULT (datetime('now')))`); err != nil {
		t.Fatalf("create wallet_balances: %v", err)
	}
	return &cfg, store
}

func writeBalanceAt(t *testing.T, store *db.Store, symbol string, age time.Duration) {
	t.Helper()
	stamp := time.Now().UTC().Add(-age).Format("2006-01-02 15:04:05")
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO wallet_balances (symbol, balance, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(symbol) DO UPDATE SET updated_at = excluded.updated_at`, symbol, 1.5, stamp); err != nil {
		t.Fatalf("write balance: %v", err)
	}
}

func touchWalletFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "wallet.enc")
	if err := os.WriteFile(p, []byte("encrypted"), 0o600); err != nil {
		t.Fatalf("write wallet: %v", err)
	}
	return p
}

// WHY THIS IS THE ONE THAT MATTERS: the poller's own banner says a wallet whose passphrase is not
// saved is "unrecoverable on the next start". A wallet file that exists with no passphrase in the
// keystore is an asset the operator believes they control and cannot open.
func TestCheckWalletReadiness_ReportsAWalletThatCannotBeOpened(t *testing.T) {
	cfg, store := walletFixture(t, touchWalletFile(t), 0, "")
	d := capabilityDomain{cfg: cfg, store: store, keystore: &fakeSecrets{unlocked: true, values: map[string]string{}}}
	var report DomainReport
	var a CapabilityAnalysis
	d.checkWalletReadiness(&report, &a)

	if len(report.Proposed) != 1 {
		t.Fatalf("a wallet file with no passphrase in the keystore must be reported; got %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Summary, walletPassphraseSecret) {
		t.Errorf("the finding must name the keystore entry; got %q", report.Proposed[0].Summary)
	}
	if !a.WalletChecked {
		t.Error("WalletChecked must be true: a wallet file existed and was examined")
	}
}

// WHY: most instances have no wallet at all. Reporting a missing wallet file would fire on every
// one of them, and a detector that fires on healthy systems trains the operator to ignore it.
func TestCheckWalletReadiness_SaysNothingWhenThereIsNoWallet(t *testing.T) {
	cfg, store := walletFixture(t, filepath.Join(t.TempDir(), "absent.enc"), 0, "")
	d := capabilityDomain{cfg: cfg, store: store, keystore: &fakeSecrets{unlocked: true, values: map[string]string{}}}
	var report DomainReport
	var a CapabilityAnalysis
	d.checkWalletReadiness(&report, &a)

	if len(report.Proposed) != 0 {
		t.Fatalf("no wallet file means nothing is claimed and nothing is broken; got %+v", report.Proposed)
	}
	if a.WalletChecked {
		t.Error("WalletChecked must be false: there was no wallet to examine")
	}
}

// WHY: SQLite's datetime('now') is UTC and carries no zone. Parsing it as LOCAL would shift every
// stamp by the host's offset — reporting a fresh balance as hours stale, or a stale one as fresh,
// depending on which side of UTC the box sits.
func TestParseSQLiteTimestamp_ReadsBareStampsAsUTC(t *testing.T) {
	got, err := parseSQLiteTimestamp("2026-07-22 12:00:00")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Errorf("parsed %v, want %v — a bare SQLite stamp is UTC, not local", got, want)
	}
	if _, err := parseSQLiteTimestamp("not a time"); err == nil {
		t.Error("an unparseable stamp must report an error rather than a zero time that reads as 1970")
	}
}
