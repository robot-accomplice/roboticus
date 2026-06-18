package admin

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/mechanic"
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
	ctx := context.Background()

	// Detection routes through the mechanic shell's config domain (propose mode):
	// Apply=false runs the single-source detector without writing.
	proposeRep, err := mechanic.RunMechanic(ctx, mechanic.Deps{ConfigPath: path}, mechanic.Options{
		Domains: []string{mechanic.DomainConfig},
		Apply:   false,
	})
	if err != nil {
		return fmt.Errorf("inspect config for repairs: %w", err)
	}
	repairs := configDomainRepairs(proposeRep)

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

	if !confirmed {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{
				configRepairActionName: map[string]any{"status": "needs_manual_action", "config_path": path, "repairs": repairs, "written": false},
			})
		} else {
			printMechanicAction(mechanicRepairAction{Name: configRepairActionName, Status: "needs_manual_action", Detail: "declined; config left unchanged"})
		}
		return nil
	}

	// Confirmed: route the apply through the shell (Apply+Confirmed) so the same
	// risk-tiered choke point that protects the heartbeat governs the write.
	applyRep, err := mechanic.RunMechanic(ctx, mechanic.Deps{ConfigPath: path}, mechanic.Options{
		Domains:   []string{mechanic.DomainConfig},
		Apply:     true,
		Confirmed: true,
	})
	if err != nil {
		return fmt.Errorf("apply config repairs: %w", err)
	}
	if errs := applyRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("apply config repairs: %w", errs[0])
	}
	applied, backupPath := configDomainApplied(applyRep)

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

// configDomainRepairs extracts the proposed []core.ConfigRepair from the config
// domain's propose-mode Detail in a mechanic report.
func configDomainRepairs(rep mechanic.MechanicReport) []core.ConfigRepair {
	for _, d := range rep.Domains {
		if d.Domain == mechanic.DomainConfig {
			if res, ok := d.Detail.(mechanic.ConfigProposeResult); ok {
				return res.Repairs
			}
		}
	}
	return nil
}

// configDomainApplied extracts the applied repairs and backup path from the
// config domain's apply-mode Detail in a mechanic report.
func configDomainApplied(rep mechanic.MechanicReport) ([]core.ConfigRepair, string) {
	for _, d := range rep.Domains {
		if d.Domain == mechanic.DomainConfig {
			if res, ok := d.Detail.(mechanic.ConfigApplyResult); ok {
				return res.Repairs, res.BackupPath
			}
		}
	}
	return nil, ""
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
