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

// pluginsSkillsActionName is the mechanic step label for the plugins/skills pass.
const pluginsSkillsActionName = "plugins_skills"

// newMechanicPluginsSkillsCmd builds `mechanic plugins-skills`: the prompt-first
// capability-layer reconciliation. It reconciles installed-but-not-loadable
// plugins and stale skills via the propose-only domain, prints each proposal,
// and — on explicit confirmation — quarantines dead plugin dirs (reversible) and
// retires stale skills (enabled=0, reversible). On decline it does nothing.
//
// Prompt-first is mandatory: the domain quarantines plugin installs and disables
// skills, so it only acts after confirmation. The non-interactive heartbeat
// NEVER reaches this path — it is report-only.
func newMechanicPluginsSkillsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "plugins-skills",
		Short: "Propose and (on confirmation) reconcile dead plugins and stale skills",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMechanicPluginsSkills()
		},
	}
}

func runMechanicPluginsSkills() error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	dbPath := cfg.Database.Path
	if dbPath == "" {
		dbPath = core.DefaultConfig().Database.Path
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}
	defer func() { _ = store.Close() }()

	jsonOut := viper.GetBool("json")
	ctx := context.Background()
	deps := mechanic.Deps{Store: store, Config: &cfg}

	if !jsonOut {
		printMechanicSection("Plugins and skills")
	}

	// Propose mode (Apply=false) reconciles without mutating anything.
	proposeRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains: []string{mechanic.DomainPluginsSkills},
		Apply:   false,
	})
	if err != nil {
		return fmt.Errorf("inspect plugins and skills: %w", err)
	}
	if errs := proposeRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("inspect plugins and skills: %w", errs[0])
	}
	proposed := domainProposed(proposeRep, mechanic.DomainPluginsSkills)

	if len(proposed) == 0 {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{pluginsSkillsActionName: map[string]any{"status": "healthy", "findings": []any{}}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: pluginsSkillsActionName, Status: "healthy", Detail: "no dead plugins or stale skills found"})
		}
		return nil
	}

	if !jsonOut {
		printMechanicAction(mechanicRepairAction{
			Name:   pluginsSkillsActionName,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d reconciliation candidate(s) found", len(proposed)),
		})
		for _, a := range proposed {
			printMechanicProposal(a)
		}
	}

	// Prompt-first: only act on explicit confirmation. Under --json there is no
	// interactive operator, so we report the proposal and decline to act.
	confirmed := false
	if !jsonOut {
		confirmed = confirmMechanicAction(
			"Quarantine dead plugins (reversible) and retire stale skills (enabled=0, reversible)?",
			fmt.Sprintf("reconcile %d candidate(s)", len(proposed)),
		)
	}

	if !confirmed {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{pluginsSkillsActionName: map[string]any{"status": "needs_manual_action", "findings": actionSummaries(proposed), "applied": false}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: pluginsSkillsActionName, Status: "needs_manual_action", Detail: "declined; plugins and skills left unchanged"})
		}
		return nil
	}

	// Confirmed: route the apply through the shell (Apply+Confirmed) so the same
	// risk-tiered choke point that protects the heartbeat governs the change.
	applyRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains:   []string{mechanic.DomainPluginsSkills},
		Apply:     true,
		Confirmed: true,
	})
	if err != nil {
		return fmt.Errorf("reconcile plugins and skills: %w", err)
	}
	if errs := applyRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("reconcile plugins and skills: %w", errs[0])
	}
	applied := domainApplied(applyRep, mechanic.DomainPluginsSkills)

	if jsonOut {
		cmdutil.PrintJSON(map[string]any{pluginsSkillsActionName: map[string]any{"status": "repaired", "findings": actionSummaries(applied), "applied": true}})
	} else {
		printMechanicAction(mechanicRepairAction{
			Name:   pluginsSkillsActionName,
			Status: "repaired",
			Detail: fmt.Sprintf("reconciled %d candidate(s) (reversible)", len(applied)),
		})
	}
	return nil
}
