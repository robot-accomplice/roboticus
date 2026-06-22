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

// securityActionName is the mechanic step label for the security posture audit.
const securityActionName = "security_audit"

// newMechanicSecurityCmd builds `mechanic security`: the prompt-first security
// posture audit and repair. It surfaces keystore-health, protected/allowed-path
// drift, and sandbox-sanity findings via the security domain, classified as
// REPAIRABLE (safe normalize/tighten — applied on confirmation) or MANUAL (needs
// operator judgment — never auto-applied). When repairable findings exist it
// prompts (y/N) and, on confirm, backs up and rewrites the config; manual
// findings are always reported, never applied. The non-interactive heartbeat
// NEVER applies (it is report-only by the runner's risk-tiered choke point).
func newMechanicSecurityCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "security",
		Short: "Report security posture findings and (on confirmation) apply the safe ones",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMechanicSecurity()
		},
	}
}

func runMechanicSecurity() error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	path := viper.ConfigFileUsed()
	if path == "" {
		path = core.ConfigFilePath()
	}
	jsonOut := viper.GetBool("json")
	ctx := context.Background()

	if !jsonOut {
		printMechanicSection("Security audit")
	}

	// Detection: propose mode (Apply=false) classifies findings without writing.
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{Config: &cfg, ConfigPath: path}, mechanic.Options{
		Domains: []string{mechanic.DomainSecurity},
		Apply:   false,
	})
	if err != nil {
		return fmt.Errorf("audit security posture: %w", err)
	}
	if errs := rep.Errors(); len(errs) > 0 {
		return fmt.Errorf("audit security posture: %w", errs[0])
	}
	repairable, manual := securityFindingsSplit(rep)

	if len(repairable) == 0 && len(manual) == 0 {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{securityActionName: map[string]any{"status": "healthy", "findings": []any{}}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: securityActionName, Status: "healthy", Detail: "no security posture issues detected"})
		}
		return nil
	}

	if jsonOut {
		// No interactive operator under --json: report the classification, write nothing.
		cmdutil.PrintJSON(map[string]any{securityActionName: map[string]any{
			"status":     "needs_action",
			"repairable": actionSummariesSec(repairable),
			"manual":     actionSummariesSec(manual),
			"written":    false,
		}})
		return nil
	}

	printMechanicAction(mechanicRepairAction{
		Name:   securityActionName,
		Status: "needs_action",
		Detail: fmt.Sprintf("%d repairable + %d manual posture finding(s)", len(repairable), len(manual)),
	})
	if len(repairable) > 0 {
		fmt.Printf("  Repairable (applied on confirmation):\n")
		for _, f := range repairable {
			printMechanicSecurityFinding(f)
		}
	}
	if len(manual) > 0 {
		fmt.Printf("  Manual (needs your action; never auto-applied):\n")
		for _, f := range manual {
			printMechanicSecurityFinding(f)
		}
	}

	// If there is nothing safe to apply, do not prompt — just report the manual set.
	if len(repairable) == 0 {
		printMechanicAction(mechanicRepairAction{Name: securityActionName, Status: "needs_manual_action", Detail: "only manual findings; nothing to apply (review them by hand)"})
		return nil
	}

	confirmed := confirmMechanicAction(
		"Back up the current config and apply the safe security repairs (normalize/tighten only)?",
		fmt.Sprintf("write %d safe repair(s) to %s (original saved to backups/)", len(repairable), path),
	)
	if !confirmed {
		printMechanicAction(mechanicRepairAction{Name: securityActionName, Status: "needs_manual_action", Detail: "declined; config left unchanged"})
		return nil
	}

	// Confirmed: route the apply through the shell (Apply+Confirmed) so the same
	// risk-tiered choke point that protects the heartbeat governs the write.
	applyRep, err := mechanic.RunMechanic(ctx, mechanic.Deps{Config: &cfg, ConfigPath: path}, mechanic.Options{
		Domains:   []string{mechanic.DomainSecurity},
		Apply:     true,
		Confirmed: true,
	})
	if err != nil {
		return fmt.Errorf("apply security repairs: %w", err)
	}
	if errs := applyRep.Errors(); len(errs) > 0 {
		return fmt.Errorf("apply security repairs: %w", errs[0])
	}
	applied := domainApplied(applyRep, mechanic.DomainSecurity)
	_, remainingManual := securityFindingsSplit(applyRep)
	backupPath := securityBackupPath(applyRep)

	printMechanicAction(mechanicRepairAction{
		Name:   securityActionName,
		Status: "repaired",
		Detail: fmt.Sprintf("applied %d safe repair(s); original backed up to %s", len(applied), backupPath),
	})
	for _, a := range applied {
		printMechanicProposal(a)
	}
	if len(remainingManual) > 0 {
		printMechanicAction(mechanicRepairAction{
			Name:   securityActionName,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d manual finding(s) still need your action (not auto-applied)", len(remainingManual)),
		})
		for _, f := range remainingManual {
			printMechanicSecurityFinding(f)
		}
	}
	return nil
}

// securityFindingsSplit extracts the security domain's typed posture report from
// a mechanic report and splits its findings into (repairable, manual).
func securityFindingsSplit(rep mechanic.MechanicReport) (repairable, manual []mechanic.SecurityFinding) {
	for _, d := range rep.Domains {
		if d.Domain != mechanic.DomainSecurity {
			continue
		}
		report, ok := d.Detail.(mechanic.SecurityPostureReport)
		if !ok {
			continue
		}
		for _, f := range report.Findings {
			if f.Repairable {
				repairable = append(repairable, f)
			} else {
				manual = append(manual, f)
			}
		}
	}
	return repairable, manual
}

// securityBackupPath extracts the backup path of an applied security repair pass.
func securityBackupPath(rep mechanic.MechanicReport) string {
	for _, d := range rep.Domains {
		if d.Domain == mechanic.DomainSecurity {
			if report, ok := d.Detail.(mechanic.SecurityPostureReport); ok {
				return report.BackupPath
			}
		}
	}
	return ""
}

// actionSummariesSec projects findings to their "check: detail" strings for JSON.
func actionSummariesSec(findings []mechanic.SecurityFinding) []string {
	out := make([]string, 0, len(findings))
	for _, f := range findings {
		out = append(out, fmt.Sprintf("%s: %s", f.Check, f.Detail))
	}
	return out
}

// printMechanicSecurityFinding prints one finding as an indented themed line,
// reusing the design language rather than hardcoding glyphs.
func printMechanicSecurityFinding(f mechanic.SecurityFinding) {
	theme := mechanicCLITheme()
	fmt.Printf("    %s %s\n",
		theme.CLIFieldLabel(f.Check, mechanicActionNameWidth),
		theme.CLIError(f.Detail),
	)
}
