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

		printAgentField("Agent", fmt.Sprintf("%s (%s)", snapshot.AgentName, snapshot.AgentStatus))
		if snapshot.Model != "" {
			printAgentField("Model", snapshot.Model)
		}
		printAgentField("Uptime", snapshot.Uptime)
		fmt.Println()

		printAgentField("Sessions", fmt.Sprintf("%d active", snapshot.SessionsActive))
		if snapshot.SkillsTotal > 0 {
			printAgentField("Skills", fmt.Sprintf("%d/%d enabled", snapshot.SkillsEnabled, snapshot.SkillsTotal))
		}
		printAgentField("Cron", fmt.Sprintf("%d jobs (%d failed)", snapshot.CronJobs, snapshot.CronFailed))
		printAgentField("Cache", fmt.Sprintf("%.1f%% hit rate", snapshot.CacheHitRatePct))
		printAgentField("Wallet", fmt.Sprintf("%.2f %s", snapshot.WalletBalance, snapshot.WalletToken))
		embedDesc := snapshot.Embedding.Mode
		if snapshot.Embedding.Model != "" {
			embedDesc = fmt.Sprintf("%s (%s)", snapshot.Embedding.Mode, snapshot.Embedding.Model)
		}
		if snapshot.Embedding.Detail != "" {
			embedDesc = fmt.Sprintf("%s — %s", embedDesc, snapshot.Embedding.Detail)
		}
		printAgentField("Embedding", embedDesc)

		fmt.Println()

		if len(snapshot.Providers) > 0 {
			printAgentField("Providers", fmt.Sprintf("%d configured", len(snapshot.Providers)))
			rows := make([][]string, 0, len(snapshot.Providers))
			for _, provider := range snapshot.Providers {
				rows = append(rows, []string{provider.Name, provider.State})
			}
			cmdutil.OutputTable([]string{"Provider", "State"}, rows)
		}

		fmt.Println()

		if len(snapshot.Channels) > 0 {
			rows := make([][]string, 0, len(snapshot.Channels))
			for _, channel := range snapshot.Channels {
				rows = append(rows, []string{channel.Platform, channel.Status})
			}
			cmdutil.OutputTable([]string{"Channel", "Status"}, rows)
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
