package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/statusstate"
	"strings"

	"github.com/spf13/cobra"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Display agent health and status",
	RunE: func(cmd *cobra.Command, args []string) error {
		snapshot, err := readLocalStatusSnapshot(commandContext(cmd))
		if err != nil {
			return err
		}

		fmt.Printf("Agent: %s (%s)\n", snapshot.AgentName, snapshot.AgentStatus)
		if snapshot.Model != "" {
			fmt.Printf("Model: %s\n", snapshot.Model)
		}
		fmt.Printf("Uptime: %s\n", snapshot.Uptime)
		fmt.Println()

		fmt.Printf("Sessions: %d active\n", snapshot.SessionsActive)
		if snapshot.SkillsTotal > 0 {
			fmt.Printf("Skills: %d/%d enabled\n", snapshot.SkillsEnabled, snapshot.SkillsTotal)
		}
		fmt.Printf("Cron: %d jobs (%d failed)\n", snapshot.CronJobs, snapshot.CronFailed)
		fmt.Printf("Cache: %.1f%% hit rate\n", snapshot.CacheHitRatePct)
		fmt.Printf("Wallet: %.2f %s\n", snapshot.WalletBalance, snapshot.WalletToken)

		fmt.Println()

		if len(snapshot.Providers) > 0 {
			fmt.Printf("Providers: %d configured\n", len(snapshot.Providers))
			for _, provider := range snapshot.Providers {
				fmt.Printf("  %s: %s\n", provider.Name, provider.State)
			}
		}

		fmt.Println()

		if len(snapshot.Channels) > 0 {
			fmt.Println("Channels:")
			for _, channel := range snapshot.Channels {
				fmt.Printf("  %s: %s\n", channel.Platform, channel.Status)
			}
		}

		return nil
	},
}

func readLocalStatusSnapshot(ctx context.Context) (statusstate.Snapshot, error) {
	cfg, store, closeStore, err := openStatusStore()
	if err != nil {
		return statusstate.Snapshot{}, err
	}
	defer closeStore()
	return statusstate.BuildSnapshot(ctx, store, &cfg)
}

func openStatusStore() (core.Config, *db.Store, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return core.Config{}, nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		return cfg, nil, func() {}, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil, func() {}, nil
		}
		return cfg, nil, func() {}, fmt.Errorf("read status database: %w", err)
	}
	restoreLogLevel := suppressSessionInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return cfg, nil, func() {}, fmt.Errorf("open status database: %w", err)
	}
	return cfg, store, func() { _ = store.Close() }, nil
}
