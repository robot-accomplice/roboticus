package admin

import (
	"context"
	"fmt"
	"os"
	"time"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/daemoncontrol"

	"github.com/spf13/cobra"
)

// resetRequestTimeout bounds the CLI's wait for a daemon-routed reset. TruncateAllData
// runs in one transaction on the daemon's connection; generous so a large DB does not
// abandon a still-running truncate, but far below an indefinite wait.
const resetRequestTimeout = 2 * time.Minute

var resetCmd = &cobra.Command{
	Use:   "reset",
	Short: "Reset all data (preserves schema)",
	Long:  `Truncates all data tables in the database. Schema version is preserved.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}

		confirmed, confirmErr := cmdutil.ConfirmDangerousAction(os.Stdin, cmd.OutOrStdout(), cmdutil.CLITheme(), cmdutil.DangerousConfirmation{
			Action:       "Reset runtime data",
			Target:       cfg.Database.Path,
			Impact:       "Permanently deletes all database data while preserving schema and migrations.",
			ConfirmToken: "YES",
		})
		if confirmErr != nil {
			return confirmErr
		}
		if !confirmed {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Aborted.")
			return nil
		}

		// Route through the running daemon when one is up, so the truncate runs on
		// the daemon's own connection instead of opening the live DB from a second
		// process (the cross-process writer-contention/corruption vector). Mirrors
		// daemon-routed `mechanic --repair`.
		endpoint := mechanicDaemonEndpoint(cfg)
		client := daemoncontrol.Client{Endpoint: endpoint, Timeout: resetRequestTimeout, APIKey: cmdutil.DaemonAPIKey()}
		pingCtx, cancelPing := context.WithTimeout(cmd.Context(), 2*time.Second)
		daemonUp, refused := client.Running(pingCtx)
		cancelPing()
		if refused != nil {
			// The daemon is running and refused us. A local truncate now would write the live
			// database from a second process, so abort.
			return fmt.Errorf("reset aborted, no data deleted: %w", refused)
		}
		if daemonUp {
			if _, err := client.RunReset(cmd.Context()); err != nil {
				return fmt.Errorf("reset via daemon failed: %w", err)
			}
			fmt.Println("All data has been deleted (via the running daemon). Schema preserved.")
			return nil
		}

		// No daemon up: safe to operate the DB locally from this process.
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()

		if err := store.TruncateAllData(); err != nil {
			return fmt.Errorf("reset failed: %w", err)
		}

		fmt.Println("All data has been deleted. Schema preserved.")
		return nil
	},
}
