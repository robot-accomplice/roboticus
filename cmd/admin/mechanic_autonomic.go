package admin

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/mechanic"
)

// autonomicActionName is the mechanic step label for autonomic self-heals, kept as a
// constant so the CLI line and any JSON projection share one name.
const autonomicActionName = "autonomic_self_heal"

// autonomicApplyDomains are the propose-only, config-writing autonomic domains the
// `mechanic autonomic` command can apply after operator confirmation. model-fit is
// intentionally excluded: it is advisory-only (it never writes a config change), so it
// is surfaced on the heartbeat and via model tooling, not applied through this path.
var autonomicApplyDomains = []string{mechanic.DomainAutonomic, mechanic.DomainToolBloat}

// newMechanicAutonomicCmd builds `mechanic autonomic`: the prompt-first operator ACT
// surface for the diagnostics-driven self-heal domains (memory-pressure ctx_size and
// tool-surface-bloat top_k). It CONCLUDES from the recorded turn_diagnostics in propose
// mode, prints each recommendation, prompts (y/N), and on confirm applies through the
// SAME risk-tiered choke point that governs the maintenance heartbeat. This is the apply
// path the heartbeat points operators at; the heartbeat itself is report-only and never
// writes. Mirrors `mechanic config-repair` — both heal config prompt-first, so neither
// belongs in the auto-applying `mechanic --repair` phase.
func newMechanicAutonomicCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "autonomic",
		Short: "Propose and (on confirmation) apply diagnostics-driven self-heals (ctx_size, tool top_k)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMechanicAutonomic()
		},
	}
}

func runMechanicAutonomic() error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	path := viper.ConfigFileUsed()
	if path == "" {
		path = core.ConfigFilePath()
	}
	dbPath := cfg.Database.Path
	if dbPath == "" {
		dbPath = core.DefaultConfig().Database.Path
	}
	jsonOut := viper.GetBool("json")
	ctx := context.Background()

	store, err := db.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = store.Close() }()

	deps := mechanic.Deps{Store: store, Config: &cfg, ConfigPath: path}

	// Detection routes through the shell in propose mode (Apply=false): the pure
	// CONCLUDE logic runs against recorded diagnostics without writing.
	proposeRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains: autonomicApplyDomains,
		Apply:   false,
	})
	if err != nil {
		return fmt.Errorf("inspect autonomic self-heals: %w", err)
	}
	if errs := proposeRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("inspect autonomic self-heals: %w", errs[0])
	}
	proposals := proposeRep.Proposed()

	if !jsonOut {
		printMechanicSection("Autonomic self-heal")
	}

	if len(proposals) == 0 {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{autonomicActionName: map[string]any{"status": "healthy", "proposals": []any{}}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: autonomicActionName, Status: "healthy", Detail: "recorded diagnostics show nothing to self-heal"})
		}
		return nil
	}

	// Surface each recommendation before asking.
	if !jsonOut {
		printMechanicAction(mechanicRepairAction{
			Name:   autonomicActionName,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d diagnostics-driven self-heal(s) recommended", len(proposals)),
		})
		for _, a := range proposals {
			printMechanicAutonomicProposal(a)
		}
	}

	// Prompt-first: only write on explicit confirmation. Under --json there is no
	// interactive operator, so we report the proposal and decline to write.
	confirmed := false
	if !jsonOut {
		confirmed = confirmMechanicAction(
			"Back up the current config and apply the recommended self-heal(s)?",
			fmt.Sprintf("write %d config change(s) to %s (original saved to backups/)", len(proposals), path),
		)
	}

	if !confirmed {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{autonomicActionName: map[string]any{"status": "needs_manual_action", "proposals": proposals, "written": false}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: autonomicActionName, Status: "needs_manual_action", Detail: "declined; config left unchanged"})
		}
		return nil
	}

	// Confirmed: route the apply through the shell (Apply+Confirmed) so the same
	// risk-tiered choke point that protects the heartbeat governs the write.
	applyRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains:   autonomicApplyDomains,
		Apply:     true,
		Confirmed: true,
	})
	if err != nil {
		return fmt.Errorf("apply autonomic self-heals: %w", err)
	}
	if errs := applyRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("apply autonomic self-heals: %w", errs[0])
	}
	applied := applyRep.AutoApplied()

	if jsonOut {
		cmdutil.PrintJSON(map[string]any{autonomicActionName: map[string]any{"status": "repaired", "applied": applied, "written": true}})
	} else {
		printMechanicAction(mechanicRepairAction{
			Name:   autonomicActionName,
			Status: "repaired",
			Detail: fmt.Sprintf("applied %d self-heal(s); original config backed up", len(applied)),
		})
		for _, a := range applied {
			printMechanicAutonomicProposal(a)
		}
	}
	return nil
}

// printMechanicAutonomicProposal prints one proposed/applied self-heal (summary + how to
// reverse) using the mechanic CLI theme, reusing the design language rather than
// hardcoding glyphs.
func printMechanicAutonomicProposal(a mechanic.Action) {
	theme := mechanicCLITheme()
	fmt.Printf("    %s\n", theme.CLISuccess(a.Summary))
	if a.Reversal != "" {
		fmt.Printf("        %s %s\n", theme.CLIMuted("undo:"), theme.CLIMuted(a.Reversal))
	}
}
