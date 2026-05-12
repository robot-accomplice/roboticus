package admin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/db"
	"roboticus/internal/statsstate"

	"github.com/rs/zerolog"
)

var metricsCmd = &cobra.Command{
	Use:   "metrics",
	Short: "View cost, cache, and capacity metrics",
}

var metricsCostsCmd = &cobra.Command{
	Use:   "costs",
	Short: "Show LLM usage costs",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalCosts(adminCommandContext(cmd), 500)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var metricsCacheCmd = &cobra.Command{
	Use:   "cache",
	Short: "Show cache hit/miss statistics",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalCacheStats(adminCommandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var metricsCapacityCmd = &cobra.Command{
	Use:   "capacity",
	Short: "Show system capacity and rate limits",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalCapacity()
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var metricsTransactionsCmd = &cobra.Command{
	Use:   "transactions",
	Short: "Show transaction metrics",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalTransactions(adminCommandContext(cmd), 50)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

func readLocalCosts(ctx context.Context, limit int) (map[string]any, error) {
	store, closeStore, err := openStatsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return statsstate.ReadCosts(ctx, store, limit)
}

func readLocalCacheStats(ctx context.Context) (map[string]any, error) {
	store, closeStore, err := openStatsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return statsstate.ReadCacheStats(ctx, store)
}

func readLocalTransactions(ctx context.Context, limit int) (map[string]any, error) {
	store, closeStore, err := openStatsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return statsstate.ReadTransactions(ctx, store, limit)
}

func readLocalCapacity() (map[string]any, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	providers := make([]map[string]any, 0, len(names))
	for _, name := range names {
		provider := cfg.Providers[name]
		providers = append(providers, map[string]any{
			"name":        name,
			"tier":        provider.Tier,
			"local":       provider.IsLocal,
			"tpm_limit":   provider.TPMLimit,
			"rpm_limit":   provider.RPMLimit,
			"state":       "configured",
			"evidence":    "local_config_only",
			"live_usage":  "unavailable_without_runtime_telemetry",
			"live_health": "not_claimed",
		})
	}
	return map[string]any{
		"providers": providers,
		"source":    "local_config_only",
		"note":      "configured provider limits only; live headroom requires runtime telemetry",
	}, nil
}

func readLocalEfficiency(ctx context.Context, period string) (map[string]any, error) {
	store, closeStore, err := openStatsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return statsstate.ReadEfficiency(ctx, store, period)
}

func openStatsStore() (*db.Store, func(), error) {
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
		return nil, func() {}, fmt.Errorf("read stats database: %w", err)
	}
	restoreLogLevel := suppressStatsInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, func() {}, fmt.Errorf("open stats database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func suppressStatsInfoLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous <= zerolog.InfoLevel {
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
}

func init() {
	metricsTransactionsCmd.Flags().String("hours", "24", "number of hours to look back")
	metricsCmd.AddCommand(metricsCostsCmd, metricsCacheCmd, metricsCapacityCmd, metricsTransactionsCmd)
}
