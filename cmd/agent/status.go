package agent

import (
	"context"
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/statusview"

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
		if snapshot.Version != "" {
			printAgentField("Version", snapshot.Version)
		}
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

func readLocalStatusSnapshot(ctx context.Context) (statusview.Snapshot, error) {
	cfg, store, closeStore, err := openStatusStore()
	if err != nil {
		return statusview.Snapshot{}, err
	}
	defer closeStore()
	return statusview.BuildSnapshot(ctx, store, &cfg)
}

// openStatusStore opens the optional state store (nil when absent) plus the
// resolved config the status snapshot needs. Delegates to the shared cmdutil
// helper (CA2); the (config, store) return order keeps the caller unchanged.
func openStatusStore() (core.Config, *db.Store, func(), error) {
	store, cfg, closeStore, err := cmdutil.OpenStoreOptionalWithConfig()
	return cfg, store, closeStore, err
}
