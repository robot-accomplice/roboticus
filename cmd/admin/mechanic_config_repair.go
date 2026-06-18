package admin

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
)

// configRepairActionName is the mechanic step label for config repairs, kept as
// a constant so the CLI line and any future JSON projection share one name.
const configRepairActionName = "config_repair"

// newMechanicConfigRepairCmd builds `mechanic config-repair`: the prompt-first
// durable config heal. It loads the on-disk config, computes the proposed
// repairs via the single-source core detector, and — if any — prints each
// (field: current -> proposed) using the mechanic CLI style helpers and prompts
// the operator (y/N). On confirm it backs up the TOML and rewrites the healed
// config so the file validates; on decline it does nothing.
//
// Prompt-first is mandatory (operator decision 2026-06-18): the mechanic auto-
// rewrites the TOML, but only after explicit confirmation. The non-interactive
// heartbeat NEVER reaches this path — it is report-only (see daemon).
func newMechanicConfigRepairCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "config-repair",
		Short: "Propose and (on confirmation) durably heal an invalid persisted config",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMechanicConfigRepair()
		},
	}
}

func runMechanicConfigRepair() error {
	path := viper.ConfigFileUsed()
	if path == "" {
		path = core.ConfigFilePath()
	}
	jsonOut := viper.GetBool("json")

	repairs, err := core.ProposedConfigRepairs(path)
	if err != nil {
		return fmt.Errorf("inspect config for repairs: %w", err)
	}

	if !jsonOut {
		printMechanicSection("Config repair")
	}

	if len(repairs) == 0 {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{
				configRepairActionName: map[string]any{"status": "healthy", "config_path": path, "repairs": []any{}},
			})
		} else {
			printMechanicAction(mechanicRepairAction{Name: configRepairActionName, Status: "healthy", Detail: "persisted config is valid; nothing to repair"})
		}
		return nil
	}

	// Surface the proposal (field: current -> proposed) before asking.
	if !jsonOut {
		printMechanicAction(mechanicRepairAction{
			Name:   configRepairActionName,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d invalid config value(s) found in %s", len(repairs), path),
		})
		for _, r := range repairs {
			printMechanicConfigRepairProposal(r)
		}
	}

	// Prompt-first: only rewrite on explicit confirmation. Under --json there is
	// no interactive operator, so we report the proposal and decline to write.
	confirmed := false
	if !jsonOut {
		confirmed = confirmMechanicAction(
			"Back up the current config and rewrite it with the healed values?",
			fmt.Sprintf("write %d healed field(s) to %s (original saved to backups/)", len(repairs), path),
		)
	}

	applied, backupPath, err := core.ApplyConfigRepairs(path, confirmed)
	if err != nil {
		return fmt.Errorf("apply config repairs: %w", err)
	}

	if !confirmed {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{
				configRepairActionName: map[string]any{"status": "needs_manual_action", "config_path": path, "repairs": applied, "written": false},
			})
		} else {
			printMechanicAction(mechanicRepairAction{Name: configRepairActionName, Status: "needs_manual_action", Detail: "declined; config left unchanged"})
		}
		return nil
	}

	if jsonOut {
		cmdutil.PrintJSON(map[string]any{
			configRepairActionName: map[string]any{"status": "repaired", "config_path": path, "repairs": applied, "written": true, "backup": backupPath},
		})
	} else {
		printMechanicAction(mechanicRepairAction{
			Name:   configRepairActionName,
			Status: "repaired",
			Detail: fmt.Sprintf("rewrote %d field(s); original backed up to %s", len(applied), backupPath),
		})
	}
	return nil
}

// printMechanicConfigRepairProposal prints one proposed repair as an indented
// "field: current -> proposed" line using the mechanic CLI theme, so the
// proposal reuses the design language rather than hardcoding glyphs.
func printMechanicConfigRepairProposal(r core.ConfigRepair) {
	theme := mechanicCLITheme()
	fmt.Printf("    %s %s %s %s\n",
		theme.CLIFieldLabel(r.Field, mechanicActionNameWidth),
		theme.CLIError(quoteConfigValue(r.Current)),
		theme.CLIMuted("->"),
		theme.CLISuccess(quoteConfigValue(r.Proposed)),
	)
}

func quoteConfigValue(v string) string {
	if v == "" {
		return "(empty)"
	}
	return fmt.Sprintf("%q", v)
}
