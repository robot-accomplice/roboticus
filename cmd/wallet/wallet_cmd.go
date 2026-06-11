package wallet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/walletstate"
	"strings"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
)

var walletCmd = &cobra.Command{
	Use:   "wallet",
	Short: "Wallet balance and address management",
}

var walletBalanceCmd = &cobra.Command{
	Use:   "balance",
	Short: "Show wallet balance",
	RunE: func(cmd *cobra.Command, args []string) error {
		balance, err := readLocalWalletBalance(cmd.Context())
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(balance)
		return nil
	},
}

var walletAddressCmd = &cobra.Command{
	Use:   "address",
	Short: "Show wallet address",
	RunE: func(cmd *cobra.Command, args []string) error {
		address, err := readLocalWalletAddress(cmd.Context())
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(address)
		return nil
	},
}

var walletShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show wallet summary with treasury policy",
	RunE: func(cmd *cobra.Command, args []string) error {
		balance, address, treasury, err := readLocalWalletSummary(cmd.Context())
		if err != nil {
			return err
		}

		if address.Address != "" {
			printWalletField("Wallet address", address.Address)
		}

		// Chain.
		if balance.Network != "" || balance.ChainID != 0 {
			printWalletField("Chain", fmt.Sprintf("%s (%d)", balance.Network, balance.ChainID))
		}

		// Balance.
		printWalletField("Balance", fmt.Sprintf("%.2f %s", balance.Balance, balance.Currency))

		fmt.Println()
		printWalletField("Per-payment cap", fmt.Sprintf("$%.2f", treasury.PerPaymentCap))
		printWalletField("Daily budget", fmt.Sprintf("$%.2f", treasury.DailyCap))
		printWalletField("Minimum reserve", fmt.Sprintf("$%.2f", treasury.MinimumReserve))

		// Tokens.
		fmt.Println()
		if len(balance.Tokens) == 0 {
			printWalletField("Tokens", "none cached")
		} else {
			rows := make([][]string, 0, len(balance.Tokens))
			for _, token := range balance.Tokens {
				rows = append(rows, []string{token.Symbol, fmt.Sprintf("%.2f", token.Balance)})
			}
			cmdutil.OutputTable([]string{"Token", "Balance"}, rows)
		}

		return nil
	},
}

func printWalletField(label, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("", label, value, 16))
}

func readLocalWalletBalance(ctx context.Context) (walletstate.Balance, error) {
	store, closeStore, err := openWalletStore()
	if err != nil {
		return walletstate.EmptyBalance(), err
	}
	defer closeStore()
	return walletstate.ReadBalance(ctx, store)
}

func readLocalWalletAddress(ctx context.Context) (walletstate.Address, error) {
	store, closeStore, err := openWalletStore()
	if err != nil {
		return walletstate.EmptyAddress(), err
	}
	defer closeStore()
	return walletstate.ReadAddress(ctx, store)
}

func readLocalWalletSummary(ctx context.Context) (walletstate.Balance, walletstate.Address, core.TreasuryConfig, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return walletstate.EmptyBalance(), walletstate.EmptyAddress(), core.TreasuryConfig{}, err
	}
	store, closeStore, err := openWalletStore()
	if err != nil {
		return walletstate.EmptyBalance(), walletstate.EmptyAddress(), cfg.Treasury, err
	}
	defer closeStore()
	balance, err := walletstate.ReadBalance(ctx, store)
	if err != nil {
		return balance, walletstate.EmptyAddress(), cfg.Treasury, err
	}
	address, err := walletstate.ReadAddress(ctx, store)
	return balance, address, cfg.Treasury, err
}

func openWalletStore() (*db.Store, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		return nil, func() {}, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, func() {}, nil
		}
		return nil, func() {}, fmt.Errorf("read wallet state database: %w", err)
	}
	restoreLogLevel := suppressWalletInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, func() {}, fmt.Errorf("open wallet state database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func suppressWalletInfoLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous <= zerolog.InfoLevel {
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
}

func init() {
	walletCmd.AddCommand(walletBalanceCmd, walletAddressCmd, walletShowCmd)
}
