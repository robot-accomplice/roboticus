package admin

import (
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"

	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/daemon"
)

var uninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Uninstall the roboticus service and optionally remove data",
	RunE: func(cmd *cobra.Command, args []string) error {
		purge, _ := cmd.Flags().GetBool("purge")
		yes, _ := cmd.Flags().GetBool("yes")

		if !yes {
			impact := "Removes the Roboticus service from the service manager."
			if purge {
				impact = "Removes the Roboticus service and permanently deletes the local instance directory."
			}
			confirmed, confirmErr := cmdutil.ConfirmDangerousAction(os.Stdin, cmd.OutOrStdout(), cmdutil.CLITheme(), cmdutil.DangerousConfirmation{
				Action:       "Uninstall Roboticus",
				Target:       core.ConfigDir(),
				Impact:       impact,
				BypassFlag:   "--yes",
				ConfirmToken: "YES",
			})
			if confirmErr != nil {
				return confirmErr
			}
			if !confirmed {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Aborted.")
				return nil
			}
		}

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			log.Warn().Err(err).Msg("failed to load config, proceeding with defaults")
			cfg = core.DefaultConfig()
		}

		if err := daemon.Uninstall(&cfg); err != nil {
			return fmt.Errorf("service uninstall failed: %w", err)
		}
		fmt.Println("Service uninstalled.")

		if purge {
			configDir := core.ConfigDir()
			fmt.Printf("Removing %s...\n", configDir)
			if err := os.RemoveAll(configDir); err != nil {
				return fmt.Errorf("failed to remove data directory: %w", err)
			}
			fmt.Println("Data directory removed.")
		}

		return nil
	},
}

func init() {
	uninstallCmd.Flags().Bool("purge", false, "also remove ~/.roboticus/ directory")
	uninstallCmd.Flags().Bool("yes", false, "skip confirmation prompt")
}
