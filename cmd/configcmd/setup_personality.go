package configcmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/channels"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/channelstate"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

var setupPersonalityCheck bool

// setupPersonalityCmd writes all four personality files (OS.toml, FIRMWARE.toml,
// OPERATOR.toml, DIRECTIVES.toml) or validates them with --check (KOP-389, KOP-390).
var setupPersonalityCmd = &cobra.Command{
	Use:   "personality",
	Short: "Guided personality setup (writes OS, FIRMWARE, OPERATOR, DIRECTIVES) or validate with --check",
	RunE: func(cmd *cobra.Command, args []string) error {
		if setupPersonalityCheck {
			return runCheckPersonalityFiles(cmd)
		}
		return runPersonalityWizard(cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	},
}

func runPersonalityWizard(in io.Reader, out, errOut io.Writer) error {
	scanner := bufio.NewScanner(in)

	cfgVal, err := cmdutil.LoadConfig()
	if err != nil {
		cfgVal = core.DefaultConfig()
	}
	workspaceDir := cfgVal.Agent.Workspace
	if workspaceDir == "" {
		workspaceDir = filepath.Join(core.ConfigDir(), "workspace")
	}

	// Q1: Agent name.
	agentName := scanPromptDefault(out, scanner, "  Agent name", "Roboticus")

	// Q2: Formality.
	formality := scanPromptChoice(out, errOut, scanner, "  Communication style (formal/balanced/casual)", "balanced", []string{"formal", "balanced", "casual"})

	// Q3: Proactiveness.
	proactiveness := scanPromptChoice(out, errOut, scanner, "  Proactiveness (wait/suggest/initiative)", "suggest", []string{"wait", "suggest", "initiative"})

	// Q4: Domain.
	domain := scanPromptChoice(out, errOut, scanner, "  Primary domain (general/developer/business/creative/research)", "general", []string{"general", "developer", "business", "creative", "research"})

	// Q5: Boundaries (FIRMWARE.toml).
	boundaries := scanPromptLine(out, scanner, "  Hard boundaries (semicolon-separated, or Enter to skip): ")

	// Q6-Q9: Operator profile (OPERATOR.toml).
	opName := scanPromptLine(out, scanner, "  Operator name (or Enter to skip): ")
	opRole := scanPromptLine(out, scanner, "  Operator role (e.g. founder, engineer, or Enter to skip): ")
	opTZ := scanPromptDefault(out, scanner, "  Operator timezone (IANA, e.g. Asia/Dubai)", "UTC")
	opEmail := scanPromptLine(out, scanner, "  Operator email address (or Enter to skip): ")
	opEmailLabel := ""
	if opEmail != "" {
		opEmailLabel = scanPromptDefault(out, scanner, "  Email label (e.g. personal/work)", "primary")
	}

	// Q10-Q11: Directives (DIRECTIVES.toml).
	priorities := scanPromptLine(out, scanner, "  Top priorities (comma-separated, or Enter to skip): ")
	workflow := scanPromptLine(out, scanner, "  Workflow notes (or Enter to skip): ")

	osContent := core.GenerateOsTOML(agentName, formality, proactiveness, domain)
	fwContent := core.GenerateFirmwareTOML(boundaries)
	opContent := core.GenerateOperatorTOML(opName, opRole, opTZ, opEmail, opEmailLabel, "")
	dirContent := core.GenerateDirectivesTOML(priorities, workflow, "")

	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		return fmt.Errorf("failed to create workspace dir: %w", err)
	}
	files := []struct {
		name    string
		content string
	}{
		{"OS.toml", osContent},
		{"FIRMWARE.toml", fwContent},
		{"OPERATOR.toml", opContent},
		{"DIRECTIVES.toml", dirContent},
	}
	for _, f := range files {
		p := filepath.Join(workspaceDir, f.name)
		if err := os.WriteFile(p, []byte(f.content), 0o600); err != nil {
			return fmt.Errorf("failed to write %s: %w", f.name, err)
		}
	}

	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintf(out, "  Personality: %s\n", agentName)
	for _, f := range files {
		_, _ = fmt.Fprintf(out, "  %s: %s\n", f.name, filepath.Join(workspaceDir, f.name))
	}
	_, _ = fmt.Fprintln(out, "\n  Personality files load at daemon boot. Restart the daemon to apply changes.")
	return nil
}

// setupChannelsCmd walks the operator through connecting one or more channels
// (Telegram, Email, Slack, Calendar) and reports final channel status (KOP-392).
var setupChannelsCmd = &cobra.Command{
	Use:   "channels",
	Short: "Guided channel setup (connect Telegram, Email, Slack, Calendar) and verify status",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		return runGuidedChannelSetup(ctx, cmd.InOrStdin(), cmd.OutOrStdout())
	},
}

func runGuidedChannelSetup(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	_, _ = fmt.Fprintln(out, "Guided channel setup (telegram, email, slack, calendar).")
	raw := scanPromptDefault(out, scanner, "Channels to connect (comma-separated, or 'none' to skip)", "telegram,email")
	if !strings.EqualFold(raw, "none") {
		for _, part := range strings.Split(raw, ",") {
			p := strings.ToLower(strings.TrimSpace(part))
			if p == "" {
				continue
			}
			_, _ = fmt.Fprintf(out, "\n--- Configuring %s ---\n", p)
			if err := channels.ConnectChannel(ctx, p, in, out); err != nil {
				return fmt.Errorf("connect %s: %w", p, err)
			}
		}
	}

	// Final channel status check.
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return fmt.Errorf("reload config for status check: %w", err)
	}
	ks, err := keystore.OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		return fmt.Errorf("open keystore for status check: %w", err)
	}
	_, _ = fmt.Fprintln(out, "\nChannel status:")
	for _, ch := range channelstate.Channels(&cfg, ks) {
		_, _ = fmt.Fprintf(out, "  %-10s %s\n", ch.Platform, ch.Status)
	}
	_, _ = fmt.Fprintln(out, "\nRestart the daemon to apply channel changes.")
	return nil
}

func scanPromptLine(out io.Writer, scanner *bufio.Scanner, prompt string) string {
	_, _ = fmt.Fprint(out, prompt)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text())
	}
	return ""
}

func scanPromptDefault(out io.Writer, scanner *bufio.Scanner, label, def string) string {
	_, _ = fmt.Fprintf(out, "%s [%s]: ", label, def)
	if scanner.Scan() {
		if v := strings.TrimSpace(scanner.Text()); v != "" {
			return v
		}
	}
	return def
}

func scanPromptChoice(out, errOut io.Writer, scanner *bufio.Scanner, label, def string, allowed []string) string {
	val := strings.ToLower(scanPromptDefault(out, scanner, label, def))
	for _, a := range allowed {
		if val == a {
			return val
		}
	}
	_, _ = fmt.Fprintf(errOut, "  (using %q)\n", def)
	return def
}
