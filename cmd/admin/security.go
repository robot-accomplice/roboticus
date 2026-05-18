package admin

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/internal/core"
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

		if len(cfg.Security.ProtectedPaths) > 0 {
			printSecurityField("Protected paths", fmt.Sprintf("%d entries", len(cfg.Security.ProtectedPaths)))
		} else {
			printSecurityField("Protected paths", "none")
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

		issues := 0

		rows := [][]string{}
		addAuditRow := func(level, check, detail string) {
			rows = append(rows, []string{level, check, detail})
		}

		// Check: API keys configured (via keystore refs).
		hasAPIKey := false
		for _, p := range cfg.Providers {
			if p.APIKeyRef != "" {
				hasAPIKey = true
			}
		}
		if !hasAPIKey {
			addAuditRow("warn", "Provider API keys", "No provider API keys found in environment")
			issues++
		} else {
			addAuditRow("ok", "Provider API keys", "present")
		}

		// Check: bind address.
		bind := cfg.Server.Bind
		if bind == "" {
			bind = "localhost"
		}
		ip := net.ParseIP(bind)
		if ip != nil && !ip.IsLoopback() && bind != "0.0.0.0" {
			addAuditRow("ok", "Bind address", bind)
		} else if bind == "0.0.0.0" || bind == "::" {
			addAuditRow("warn", "Bind address", fmt.Sprintf("%s exposes service to all interfaces", bind))
			issues++
		} else {
			addAuditRow("ok", "Bind address", fmt.Sprintf("%s (loopback)", bind))
		}

		// Check: config file permissions.
		configPath := viper.ConfigFileUsed()
		if configPath == "" {
			configPath = strings.Join([]string{os.Getenv("HOME"), ".roboticus", "roboticus.toml"}, "/")
		}
		if info, err := os.Stat(configPath); err == nil {
			perm := info.Mode().Perm()
			if perm&0o077 != 0 {
				addAuditRow("warn", "Config file permissions", fmt.Sprintf("%s has broad permissions: %o", configPath, perm))
				issues++
			} else {
				addAuditRow("ok", "Config file permissions", fmt.Sprintf("%o", perm))
			}
		}

		// Check: sandbox enabled.
		if cfg.Sandbox.Enabled {
			addAuditRow("ok", "Sandbox", "enabled")
		} else {
			addAuditRow("warn", "Sandbox", "disabled")
			issues++
		}

		// Check: approvals.
		if cfg.Approvals.Enabled {
			addAuditRow("ok", "Approval workflow", "enabled")
		} else {
			addAuditRow("info", "Approval workflow", "disabled")
		}

		// Check: wallet file encryption.
		walletPath := cfg.Wallet.Path
		if walletPath == "" {
			walletPath = filepath.Join(core.ConfigDir(), "wallet.json")
		}
		if walletData, readErr := os.ReadFile(walletPath); readErr == nil {
			// If the file parses as plain JSON, it is not encrypted.
			var parsed map[string]any
			if json.Unmarshal(walletData, &parsed) == nil {
				addAuditRow("warn", "Wallet file", fmt.Sprintf("%s appears to be plaintext JSON (not encrypted)", walletPath))
				issues++
			} else {
				addAuditRow("ok", "Wallet file", fmt.Sprintf("%s appears encrypted", walletPath))
			}
		} else if !os.IsNotExist(readErr) {
			addAuditRow("info", "Wallet file", fmt.Sprintf("could not read %s: %v", walletPath, readErr))
		}

		// Check: bind address + API key combination.
		if (bind == "0.0.0.0" || bind == "::") && !hasAPIKey {
			addAuditRow("warn", "Network exposure", "service exposed on all interfaces without API key authentication")
			issues++
		}

		// Check: rate limiting.
		if cfg.RateLimit.Enabled {
			addAuditRow("ok", "Rate limiting", fmt.Sprintf("enabled (%d req / %d sec window)", cfg.RateLimit.RequestsPerWindow, cfg.RateLimit.WindowSeconds))
		} else {
			addAuditRow("warn", "Rate limiting", "disabled")
			issues++
		}

		// Check: sandbox configuration detail.
		if cfg.Sandbox.Enabled {
			detail := ""
			if cfg.Sandbox.MaxMemoryBytes > 0 {
				detail += fmt.Sprintf("max_memory=%dMB", cfg.Sandbox.MaxMemoryBytes/(1024*1024))
			}
			if len(cfg.Sandbox.AllowedPaths) > 0 {
				if detail != "" {
					detail += ", "
				}
				detail += fmt.Sprintf("allowed_paths=%d", len(cfg.Sandbox.AllowedPaths))
			}
			if detail != "" {
				addAuditRow("ok", "Sandbox details", detail)
			}
		}

		// Check: DKIM configuration.
		if cfg.DKIM.Enabled {
			addAuditRow("ok", "DKIM verification", "enabled")
			if !cfg.DKIM.RequireValid {
				addAuditRow("warn", "DKIM signatures", "DKIM is enabled but does not require valid signatures")
				issues++
			}
		} else {
			addAuditRow("info", "DKIM verification", "disabled")
		}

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
