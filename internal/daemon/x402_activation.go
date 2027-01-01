package daemon

import (
	"context"
	"math/big"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
	"roboticus/internal/wallet"
)

// activateX402Payments wires a treasury-gated x402 payment handler onto the LLM
// service so the agent can autonomously satisfy 402 micropayment challenges. It
// is a no-op unless a wallet + RPC are configured and a wallet passphrase is
// available (Rule 3: don't run what isn't used). Every payment is gated by the
// configured TreasuryPolicy — per-payment cap, hourly/daily budgets (via the
// spend ledger), and minimum-reserve (via the USDC balance) — and recorded to
// the spend ledger. The signing wallet is whatever is at wallet.path: a
// user-imported self-custody key or the managed one.
func activateX402Payments(cfg *core.Config, ks *keystore.Keystore, store *db.Store, llmSvc *llm.Service) {
	if cfg.Wallet.RPCURL == "" || strings.TrimSpace(cfg.Wallet.Path) == "" {
		return
	}
	passphrase := ""
	if ks != nil && ks.IsUnlocked() {
		passphrase = ks.GetOrEmpty("wallet_passphrase")
	}
	if passphrase == "" {
		log.Info().Msg("x402 autonomous payments not activated: no wallet passphrase available")
		return
	}

	walletTreasury := treasuryConfigForWallet(cfg.Treasury)
	if err := wallet.ValidateTreasuryConfig(walletTreasury); err != nil {
		log.Warn().Err(err).Msg("x402 activation skipped: invalid treasury config")
		return
	}
	payWallet, err := wallet.NewWallet(wallet.WalletConfig{
		Path:       cfg.Wallet.Path,
		ChainID:    int64(cfg.Wallet.ChainID),
		RPCURL:     cfg.Wallet.RPCURL,
		Passphrase: passphrase,
	})
	if err != nil {
		log.Warn().Err(err).Msg("x402 activation skipped: wallet load failed")
		return
	}

	policy := wallet.NewTreasuryPolicy(walletTreasury)
	ledger := db.NewX402PaymentsRepository(store)

	var balanceFn func(ctx context.Context) (wallet.Money, error)
	if usdc := strings.TrimSpace(cfg.Wallet.USDCAddress); usdc != "" {
		balanceFn = func(ctx context.Context) (wallet.Money, error) {
			bal, err := payWallet.GetERC20BalanceWithContext(ctx, usdc)
			if err != nil {
				return wallet.MoneyZero(), err
			}
			// USDC has 6 decimals; Money is cents (2 decimals): cents = units/1e4.
			// Integer division truncates sub-cent DOWN — the conservative
			// direction for a reserve floor (reports slightly less, never more).
			cents := new(big.Int).Div(bal, big.NewInt(10000))
			return wallet.MoneyFromCents(cents.Int64()), nil
		}
	} else {
		log.Warn().Msg("x402 reserve gate disabled: wallet.usdc_address not set (per-payment + hourly/daily still enforced)")
	}

	llmSvc.SetPaymentHandler(wallet.NewX402HandlerGated(payWallet, policy, ledger, balanceFn))
	log.Info().
		Str("address", payWallet.Address()).
		Bool("reserve_gate", balanceFn != nil).
		Msg("x402 autonomous micropayments activated (treasury-gated)")
}

// treasuryConfigForWallet maps the app-config treasury limits onto the wallet
// package's TreasuryConfig (the policy's Money-typed enforcement input).
func treasuryConfigForWallet(c core.TreasuryConfig) wallet.TreasuryConfig {
	return wallet.TreasuryConfig{
		PerPaymentCap:        c.PerPaymentCap,
		HourlyTransferLimit:  c.HourlyTransferLimit,
		DailyTransferLimit:   c.DailyTransferLimit,
		MinimumReserve:       c.MinimumReserve,
		DailyInferenceBudget: c.DailyInferenceBudget,
	}
}
