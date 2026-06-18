package admin

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/mechanic"
)

// securityActionName is the mechanic step label for the security posture audit.
const securityActionName = "security_audit"

// newMechanicSecurityCmd builds `mechanic security`: the REPORT-AND-PROPOSE-ONLY
// security posture audit. It surfaces keystore-health, protected/allowed-path
// drift, and sandbox-sanity findings via the security domain. It offers NO
// auto-fix: security repairs are an operator decision, so the command only
// reports findings and labels them "needs approval". It never prompts to apply.
func newMechanicSecurityCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "security",
		Short: "Report security posture findings for operator review (never auto-fixes)",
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
	jsonOut := viper.GetBool("json")
	ctx := context.Background()

	if !jsonOut {
		printMechanicSection("Security audit")
	}

	// Report-only: the security domain never mutates, even under apply. We run it
	// in propose mode and surface findings; there is no confirmation prompt.
	rep, err := mechanic.RunMechanic(ctx, mechanic.Deps{Config: &cfg}, mechanic.Options{
		Domains: []string{mechanic.DomainSecurity},
		Apply:   false,
	})
	if err != nil {
		return fmt.Errorf("audit security posture: %w", err)
	}
	if errs := rep.Errors(); len(errs) > 0 {
		return fmt.Errorf("audit security posture: %w", errs[0])
	}
	findings := domainProposed(rep, mechanic.DomainSecurity)

	if len(findings) == 0 {
		if jsonOut {
			cmdutil.PrintJSON(map[string]any{securityActionName: map[string]any{"status": "healthy", "findings": []any{}}})
		} else {
			printMechanicAction(mechanicRepairAction{Name: securityActionName, Status: "healthy", Detail: "no security posture issues detected"})
		}
		return nil
	}

	if jsonOut {
		cmdutil.PrintJSON(map[string]any{securityActionName: map[string]any{"status": "needs_manual_action", "findings": actionSummaries(findings), "needs_approval": true}})
		return nil
	}

	printMechanicAction(mechanicRepairAction{
		Name:   securityActionName,
		Status: "needs_manual_action",
		Detail: fmt.Sprintf("%d posture finding(s); needs approval (the mechanic never changes security config)", len(findings)),
	})
	for _, a := range findings {
		printMechanicProposal(a)
	}
	return nil
}
