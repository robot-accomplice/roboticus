package daemon

import (
	"context"
	"math/big"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"roboticus/internal/db"
)

func TestStartWalletPollerLoopUsesWaitGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	started := make(chan struct{})
	startWalletPollerLoop(ctx, time.Hour, &wg, func(ctx context.Context) {
		close(started)
		<-ctx.Done()
	})

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("poller loop did not start")
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("waitgroup completed before poller context was cancelled")
	default:
	}

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("waitgroup did not complete after poller context cancellation")
	}
}

func TestWeiToEtherHandlesNilAndWholeEther(t *testing.T) {
	if got := weiToEther(nil); got != 0 {
		t.Fatalf("nil wei = %v, want 0", got)
	}
	oneEthWei := new(big.Int).Mul(big.NewInt(1_000_000_000_000_000_000), big.NewInt(2))
	if got := weiToEther(oneEthWei); got != 2 {
		t.Fatalf("weiToEther(2 ETH) = %v, want 2", got)
	}
}

func TestUpsertBalanceInsertsAndUpdatesBalance(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS wallet_balances (
			symbol TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', balance REAL NOT NULL DEFAULT 0.0,
			contract TEXT NOT NULL DEFAULT '', decimals INTEGER NOT NULL DEFAULT 18,
			is_native INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL DEFAULT (datetime('now')))`); err != nil {
		t.Fatalf("create wallet_balances: %v", err)
	}

	upsertBalance(ctx, store, "USDC", "USD Coin", 12.5, "0xabc", 6, false)
	upsertBalance(ctx, store, "USDC", "USD Coin", 13.75, "0xabc", 6, false)

	row := store.QueryRowContext(ctx, `SELECT name, balance, contract, decimals, is_native FROM wallet_balances WHERE symbol = ?`, "USDC")
	var name, contract string
	var balance float64
	var decimals, native int
	if err := row.Scan(&name, &balance, &contract, &decimals, &native); err != nil {
		t.Fatalf("scan balance: %v", err)
	}
	if name != "USD Coin" || balance != 13.75 || contract != "0xabc" || decimals != 6 || native != 0 {
		t.Fatalf("unexpected balance row: name=%q balance=%v contract=%q decimals=%d native=%d", name, balance, contract, decimals, native)
	}
}
