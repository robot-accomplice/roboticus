package daemon

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/wallet"
)

// walletConfigured reports whether the opt-in wallet has actually been set up: a
// wallet file present at path. A walletless install (empty path or no file) is the
// expected default, not an error. A non-"not-exist" stat error (e.g. permission)
// counts as configured-but-unreadable so the caller still surfaces it loudly.
func walletConfigured(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	if err == nil {
		return true
	}
	return !os.IsNotExist(err)
}

// startWalletPoller periodically fetches on-chain balances and caches them in
// the wallet_balances table. The poll interval is configurable via
// wallet.balance_poll_seconds (default 60s, minimum 10s to respect RPC rate limits).
func startWalletPoller(ctx context.Context, cfg *core.Config, store *db.Store, ks *keystore.Keystore, wg *sync.WaitGroup) {
	interval := cfg.Wallet.BalancePollSeconds
	if interval <= 0 {
		log.Info().Msg("wallet balance poller disabled (balance_poll_seconds=0)")
		return
	}
	if interval < 10 {
		interval = 10 // floor to avoid hitting RPC rate limits
	}

	if cfg.Wallet.RPCURL == "" {
		log.Info().Msg("wallet balance poller disabled (no rpc_url configured)")
		return
	}

	// Ensure wallet_balances table exists (handles DBs created before migration 030).
	if _, err := store.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS wallet_balances (
			symbol TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', balance REAL NOT NULL DEFAULT 0.0,
			contract TEXT NOT NULL DEFAULT '', decimals INTEGER NOT NULL DEFAULT 18,
			is_native INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL DEFAULT (datetime('now')))`); err != nil {
		log.Error().Err(err).Msg("wallet: failed to ensure wallet_balances table")
	}

	// Check for plaintext wallet and encrypt it on first run.
	result, err := wallet.MigratePlaintextWallet(cfg.Wallet.Path)
	if err != nil {
		log.Error().Err(err).Msg("wallet migration failed")
	}

	// Resolve passphrase: keystore is the ONLY source. No env vars, no machine derivation.
	passphrase := ""

	// Step 1: If migration just happened, store passphrase in keystore.
	if result != nil && result.Migrated {
		passphrase = result.Passphrase
		// Capture the store+persist errors: if either fails the passphrase is
		// memory-only and the wallet is UNRECOVERABLE next start, so the banner
		// must tell the truth rather than claim success.
		storedInKeystore := false
		if ks != nil && ks.IsUnlocked() {
			if err := ks.Set("wallet_passphrase", passphrase); err != nil {
				log.Error().Err(err).Msg("failed to store wallet passphrase in keystore; record it manually")
			} else if err := ks.Save(); err != nil {
				log.Error().Err(err).Msg("failed to persist keystore; wallet passphrase is NOT saved; record it manually")
			} else {
				storedInKeystore = true
				log.Info().Msg("wallet passphrase stored in keystore")
			}
		}
		fmt.Println()
		fmt.Println("╔══════════════════════════════════════════════════════════════════════╗")
		fmt.Println("║  WALLET ENCRYPTED, SAVE THIS PASSPHRASE (shown once only):           ║")
		fmt.Printf("║  %s    ║\n", passphrase)
		fmt.Printf("║  Address: %-56s   ║\n", result.Address)
		fmt.Println("║                                                                      ║")
		if storedInKeystore {
			fmt.Println("║  The passphrase is stored in the encrypted keystore.                ║")
		} else {
			fmt.Println("║  WARNING: it could NOT be saved, record it now or the wallet is      ║")
			fmt.Println("║  unrecoverable on the next start.                                    ║")
		}
		fmt.Println("╚══════════════════════════════════════════════════════════════════════╝")
		fmt.Println()
	}

	// Step 2: If no migration, read from keystore.
	if passphrase == "" && ks != nil && ks.IsUnlocked() {
		passphrase = ks.GetOrEmpty("wallet_passphrase")
	}

	// Step 3: Auto-migrate env var into keystore (one-time), then clear it.
	if passphrase == "" {
		if envPass := os.Getenv("ROBOTICUS_WALLET_PASSPHRASE"); envPass != "" {
			log.Warn().Msg("ROBOTICUS_WALLET_PASSPHRASE env var is deprecated, migrating to keystore")
			passphrase = envPass
			migrated := false
			if ks != nil && ks.IsUnlocked() {
				if err := ks.Set("wallet_passphrase", passphrase); err != nil {
					log.Error().Err(err).Msg("failed to store wallet passphrase in keystore during env migration")
				} else if err := ks.Save(); err != nil {
					log.Error().Err(err).Msg("failed to persist keystore during env migration; passphrase not saved")
				} else {
					migrated = true
					log.Info().Msg("wallet passphrase migrated from env var to keystore")
				}
			}
			// Only clear the env source once the keystore copy is durably saved,
			// or we'd destroy the sole copy of the passphrase.
			if migrated {
				_ = os.Unsetenv("ROBOTICUS_WALLET_PASSPHRASE")
			} else {
				log.Warn().Msg("keeping ROBOTICUS_WALLET_PASSPHRASE env var; keystore migration did not persist")
			}
		}
	}

	// Step 4: No passphrase available. Distinguish the EXPECTED walletless install
	// (the wallet is opt-in; no wallet file means it was never set up — INFO, return
	// quietly) from the genuinely broken case (a wallet file EXISTS but its passphrase
	// is missing / the keystore is locked — ERROR). Logging ERROR for the walletless
	// default fired on every fresh-install startup and made the wallet look like a fault.
	if passphrase == "" {
		if !walletConfigured(cfg.Wallet.Path) {
			log.Info().Msg("wallet not configured; balance polling disabled")
			return
		}
		log.Error().Msg("wallet: no passphrase found in keystore; unlock keystore or run wallet migration")
		return
	}

	w, err := wallet.NewWallet(wallet.WalletConfig{
		Path:       cfg.Wallet.Path,
		ChainID:    int64(cfg.Wallet.ChainID),
		RPCURL:     cfg.Wallet.RPCURL,
		Passphrase: passphrase,
	})
	if err != nil {
		log.Warn().Err(err).Msg("wallet balance poller: failed to load wallet, polling disabled")
		return
	}

	startWalletPollerLoop(ctx, time.Duration(interval)*time.Second, wg, func(ctx context.Context) {
		pollWalletBalance(ctx, w, store)
	})
	log.Info().Int("interval_s", interval).Msg("wallet balance poller started")
}

func startWalletPollerLoop(ctx context.Context, interval time.Duration, wg *sync.WaitGroup, poll func(context.Context)) {
	ticker := time.NewTicker(interval)
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		defer ticker.Stop()
		// Poll immediately on startup, then on interval.
		poll(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				poll(ctx)
			}
		}
	}()
}

func pollWalletBalance(ctx context.Context, w *wallet.Wallet, store *db.Store) {
	// Fetch native ETH balance.
	if balance, err := w.GetBalanceWithContext(ctx); err == nil {
		ethBalance := weiToEther(balance)
		upsertBalance(ctx, store, "ETH", "Ether", ethBalance, "", 18, true)
	} else {
		log.Warn().Err(err).Msg("wallet poller: failed to fetch ETH balance")
	}

	// Fetch USDC balance (Base mainnet USDC contract).
	usdcContract := "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
	if balance, err := w.GetERC20BalanceWithContext(ctx, usdcContract); err == nil {
		usdcBalance := float64(balance.Int64()) / 1e6 // USDC has 6 decimals
		upsertBalance(ctx, store, "USDC", "USD Coin", usdcBalance, usdcContract, 6, false)
	} else {
		log.Warn().Err(err).Msg("wallet poller: failed to fetch USDC balance")
	}
}

func upsertBalance(ctx context.Context, store *db.Store, symbol, name string, balance float64, contract string, decimals int, isNative bool) {
	native := 0
	if isNative {
		native = 1
	}
	_, err := store.ExecContext(ctx,
		`INSERT INTO wallet_balances (symbol, name, balance, contract, decimals, is_native, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, datetime('now'))
		 ON CONFLICT(symbol) DO UPDATE SET
		   balance = excluded.balance,
		   updated_at = datetime('now')`,
		symbol, name, balance, contract, decimals, native)
	if err != nil {
		log.Warn().Err(err).Str("symbol", symbol).Msg("wallet poller: failed to upsert balance")
	}
}

// walletMachinePassphrase was removed in v1.0.4 — deterministic derivation
// from hostname is not real security. Passphrase must be in the keystore.

func weiToEther(wei *big.Int) float64 {
	if wei == nil {
		return 0
	}
	f := new(big.Float).SetInt(wei)
	divisor := new(big.Float).SetFloat64(1e18)
	result, _ := new(big.Float).Quo(f, divisor).Float64()
	return result
}
