package admin

import (
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/internal/keystore"
	"roboticus/internal/securityaudit"
)

var securityCmd = &cobra.Command{
	Use:   "security",
	Short: "Security configuration and auditing",
	RunE: func(cmd *cobra.Command, args []string) error {
		// Default to showing security config when run without subcommand.
		return securityShowCmd.RunE(cmd, args)
	},
}

var securityShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Report security configuration",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}

		printSecurityField("Workspace only", fmt.Sprint(cfg.Security.IsWorkspaceConfined()))
		printSecurityField("Deny empty allowlist", fmt.Sprint(cfg.Security.Filesystem.DenyOnEmptyAllowlist))

		if len(cfg.Security.AllowedPaths) > 0 {
			printSecurityField("Allowed paths", fmt.Sprintf("%d entries", len(cfg.Security.AllowedPaths)))
			rows := make([][]string, 0, len(cfg.Security.AllowedPaths))
			for _, p := range cfg.Security.AllowedPaths {
				rows = append(rows, []string{p})
			}
			cmdutil.OutputTable([]string{"Path"}, rows)
		} else {
			printSecurityField("Allowed paths", "none")
		}

		printSecurityField("Sandbox enabled", fmt.Sprint(cfg.Sandbox.Enabled))
		printSecurityField("Classifier enabled", fmt.Sprint(cfg.Classifier.Enabled))
		printSecurityField("Approvals enabled", fmt.Sprint(cfg.Approvals.Enabled))

		if cfg.Approvals.Enabled && len(cfg.Approvals.GatedTools) > 0 {
			printSecurityField("Gated tools", fmt.Sprint(len(cfg.Approvals.GatedTools)))
		}

		if len(cfg.Approvals.BlockedTools) > 0 {
			printSecurityField("Blocked tools", fmt.Sprint(len(cfg.Approvals.BlockedTools)))
		}

		return nil
	},
}

var securityAuditCmd = &cobra.Command{
	Use:   "audit",
	Short: "Run security audit checks on configuration",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}

		configPath := viper.ConfigFileUsed()
		if configPath == "" {
			configPath = strings.Join([]string{os.Getenv("HOME"), ".roboticus", "roboticus.toml"}, "/")
		}

		// Posture checks come from the shared auditor so this command and the mechanic
		// security domain can never disagree (#18).
		// A keystore that cannot open is not fatal here: AuditPosture reports the provider
		// keys as unverified, and the open error is printed so the operator sees why.
		ks, ksErr := keystore.OpenKeystoreMachineForConfig(&cfg)
		if ksErr != nil {
			fmt.Fprintln(os.Stderr, "keystore:", ksErr)
		}
		findings := securityaudit.AuditPosture(cfg, configPath, ks)
		rows := make([][]string, 0, len(findings))
		for _, f := range findings {
			rows = append(rows, []string{string(f.Level), f.Check, f.Detail})
		}
		issues := securityaudit.CountIssues(findings)

		cmdutil.OutputTable([]string{"Level", "Check", "Detail"}, rows)
		fmt.Println()
		printSecurityField("Issues", fmt.Sprint(issues))
		return nil
	},
}

func init() {
	securityCmd.AddCommand(securityShowCmd, securityAuditCmd)
}

func printSecurityField(label, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("", label, value, 21))
}
