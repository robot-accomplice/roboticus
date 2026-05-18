package admin

import (
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"

	"github.com/spf13/cobra"

	"roboticus/internal/db"
)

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

		store, err := db.Open(cfg.Database.Path)
		if err != nil {
			return fmt.Errorf("failed to open database: %w", err)
		}
		defer func() { _ = store.Close() }()

		if err := store.TruncateAllData(); err != nil {
			return fmt.Errorf("reset failed: %w", err)
		}

		fmt.Println("All data has been deleted. Schema preserved.")
		return nil
	},
}
