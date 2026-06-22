package admin

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/mechanic"
)

// workspaceActionName is the mechanic step label for the workspace tidy pass.
const workspaceActionName = "workspace_tidy"

// newMechanicWorkspaceCmd builds `mechanic workspace`: the prompt-first
// workspace tidy. It scans the agent workspace root for unambiguous mechanical
// detritus (OS/editor cruft) via the propose-only workspace domain, prints each
// proposed file, and — on explicit confirmation — MOVES each to the workspace
// quarantine dir (reversible; never deleted). On decline it does nothing.
//
// Prompt-first is mandatory: the workspace domain MOVES the operator's files, so
// it only ever acts after confirmation. The non-interactive heartbeat NEVER
// reaches this path — it is report-only.
func newMechanicWorkspaceCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "workspace",
		Short: "Propose and (on confirmation) quarantine unambiguous workspace detritus",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMechanicWorkspace()
		},
	}
}

func runMechanicWorkspace() error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	root := strings.TrimSpace(cfg.Agent.Workspace)
	jsonOut := viper.GetBool("json")
	ctx := context.Background()

	// Live grounding judge for the ambiguous classes (abandoned fixtures, orphaned
	// vault notes). Built best-effort from config + keystore; nil degrades the domain
	// to mechanical-only. The judge can only ADD propose-only candidates — the
	// confirm-then-move flow below is unchanged and still gates every mutation.
	ks, _ := core.OpenKeystoreMachineForConfig(&cfg)
	judge := daemon.BuildMechanicWorkspaceJudgeFromConfig(&cfg, ks)
	vaultRoot := strings.TrimSpace(cfg.Obsidian.VaultPath)
	deps := mechanic.Deps{WorkspaceRoot: root, WorkspaceVaultRoot: vaultRoot, WorkspaceJudge: judge}

	if !jsonOut {
		printMechanicSection("Workspace tidy")
	}
	if root == "" {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{workspaceActionName: map[string]any{"status": "needs_manual_action", "detail": "workspace path is empty in effective configuration"}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: workspaceActionName, Status: "needs_manual_action", Detail: "workspace path is empty in effective configuration"})
		}
		return nil
	}

	// Propose mode (Apply=false) scans without moving anything.
	proposeRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains: []string{mechanic.DomainWorkspace},
		Apply:   false,
	})
	if err != nil {
		return fmt.Errorf("inspect workspace for detritus: %w", err)
	}
	if errs := proposeRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("inspect workspace for detritus: %w", errs[0])
	}
	proposed := workspaceDomainProposed(proposeRep)

	if len(proposed) == 0 {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{workspaceActionName: map[string]any{"status": "healthy", "workspace": root, "detritus": []any{}}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: workspaceActionName, Status: "healthy", Detail: "no workspace detritus found in " + root})
		}
		return nil
	}

	if !jsonOut {
		printMechanicAction(mechanicRepairAction{
			Name:   workspaceActionName,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d detritus file(s) found in %s", len(proposed), root),
		})
		for _, a := range proposed {
			printMechanicWorkspaceProposal(a)
		}
	}

	// Prompt-first: only move on explicit confirmation. Under --json there is no
	// interactive operator, so we report the proposal and decline to move.
	confirmed := false
	if !jsonOut {
		confirmed = confirmMechanicAction(
			"Move these files to the workspace quarantine dir (reversible)?",
			fmt.Sprintf("move %d file(s) into %s/mechanic-quarantine", len(proposed), root),
		)
	}

	if !confirmed {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{workspaceActionName: map[string]any{"status": "needs_manual_action", "workspace": root, "detritus": workspaceActionSummaries(proposed), "moved": false}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: workspaceActionName, Status: "needs_manual_action", Detail: "declined; workspace left unchanged"})
		}
		return nil
	}

	// Confirmed: route the apply through the shell (Apply+Confirmed) so the same
	// risk-tiered choke point that protects the heartbeat governs the move.
	applyRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains:   []string{mechanic.DomainWorkspace},
		Apply:     true,
		Confirmed: true,
	})
	if err != nil {
		return fmt.Errorf("quarantine workspace detritus: %w", err)
	}
	if errs := applyRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("quarantine workspace detritus: %w", errs[0])
	}
	applied := workspaceDomainApplied(applyRep)

	if jsonOut {
		cmdutil.PrintJSON(map[string]any{workspaceActionName: map[string]any{"status": "repaired", "workspace": root, "detritus": workspaceActionSummaries(applied), "moved": true}})
	} else {
		printMechanicAction(mechanicRepairAction{
			Name:   workspaceActionName,
			Status: "repaired",
			Detail: fmt.Sprintf("moved %d file(s) to the workspace quarantine dir (reversible)", len(applied)),
		})
	}
	return nil
}

// workspaceDomainProposed extracts the propose-mode actions for the workspace
// domain from a mechanic report.
func workspaceDomainProposed(rep mechanic.MechanicReport) []mechanic.Action {
	for _, d := range rep.Domains {
		if d.Domain == mechanic.DomainWorkspace {
			return d.Proposed
		}
	}
	return nil
}

// workspaceDomainApplied extracts the apply-mode actions for the workspace
// domain from a mechanic report.
func workspaceDomainApplied(rep mechanic.MechanicReport) []mechanic.Action {
	for _, d := range rep.Domains {
		if d.Domain == mechanic.DomainWorkspace {
			return d.Applied
		}
	}
	return nil
}

func workspaceActionSummaries(actions []mechanic.Action) []string {
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		out = append(out, a.Summary)
	}
	return out
}

// printMechanicWorkspaceProposal prints one proposed detritus file as an indented
// line using the mechanic CLI theme, reusing the design language rather than
// hardcoding glyphs.
func printMechanicWorkspaceProposal(a mechanic.Action) {
	theme := mechanicCLITheme()
	fmt.Printf("    %s %s\n",
		theme.CLIError(a.Summary),
		theme.CLIMuted("("+a.Reversal+")"),
	)
}
