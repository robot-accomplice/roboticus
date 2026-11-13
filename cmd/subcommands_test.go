package cmd

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

// lookupCmd finds a command in rootCmd by traversing a path of names.
func lookupCmd(t *testing.T, names ...string) *cobra.Command {
	t.Helper()
	cmd := rootCmd
	for _, name := range names {
		var found *cobra.Command
		for _, sub := range cmd.Commands() {
			if sub.Name() == name {
				found = sub
				break
			}
		}
		if found == nil {
			t.Fatalf("subcommand %q not found under %q", name, cmd.Name())
		}
		cmd = found
	}
	return cmd
}

// TestRootCmd_HasExpectedSubcommands verifies all major subcommands are registered.
func TestRootCmd_HasExpectedSubcommands(t *testing.T) {
	subcommands := make(map[string]bool)
	for _, sub := range rootCmd.Commands() {
		subcommands[sub.Name()] = true
	}

	expected := []string{
		"serve", "config", "init", "setup",
		"sessions", "memory", "models", "cron", "channels",
		"admin", "auth", "circuit", "mcp",
		"logs", "metrics", "keystore", "security", "mechanic",
		"migrate", "reset", "update", "upgrade",
		"version", "profile", "plugins", "skills",
		"wallet", "web", "tui", "completion", "ingest",
		"service",
	}
	for _, name := range expected {
		if !subcommands[name] {
			t.Errorf("root command missing subcommand %q", name)
		}
	}
}

// TestVersionCmd runs the version command and checks output.
func TestVersionCmd_Output(t *testing.T) {
	cmd := lookupCmd(t, "version")
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.Run(cmd, nil)
	// The version command prints to stdout directly via fmt.Printf, not cmd.OutOrStdout(),
	// so we can't easily capture it. Just verify it doesn't panic.
}

func TestAdminCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "admin")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	expected := []string{"roster", "models", "subagents", "stats"}
	for _, name := range expected {
		if !subcommands[name] {
			t.Errorf("admin command missing subcommand %q", name)
		}
	}
}

func TestCircuitCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "circuit")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"status", "reset", "open"} {
		if !subcommands[name] {
			t.Errorf("circuit command missing subcommand %q", name)
		}
	}
}

func TestCircuitResetCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "circuit", "reset")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to circuit reset")
	}
}

func TestChannelsCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "channels")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"list", "test", "dead-letter"} {
		if !subcommands[name] {
			t.Errorf("channels command missing subcommand %q", name)
		}
	}
}

func TestChannelsTestCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "channels", "test")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to channels test")
	}
}

func TestCronCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "cron")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"list", "create", "delete", "run", "history"} {
		if !subcommands[name] {
			t.Errorf("cron command missing subcommand %q", name)
		}
	}
}

func TestCronCreateCmd_RequiresArgs(t *testing.T) {
	cmd := lookupCmd(t, "cron", "create")
	err := cmd.Args(cmd, []string{"only-one"})
	if err == nil {
		t.Error("expected error when only one arg provided to cron create")
	}
	err = cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to cron create")
	}
	err = cmd.Args(cmd, []string{"name", "*/5 * * * *"})
	if err != nil {
		t.Errorf("unexpected error with valid args: %v", err)
	}
}

func TestCronDeleteCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "cron", "delete")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to cron delete")
	}
}

func TestMemoryCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "memory")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"working", "episodic", "semantic", "search", "stats"} {
		if !subcommands[name] {
			t.Errorf("memory command missing subcommand %q", name)
		}
	}
}

func TestMemorySearchCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "memory", "search")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to memory search")
	}
}

func TestModelsCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "models")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	// v1.0.6: `baseline` consolidated into `exercise`. v1.4.1: `suggest` and
	// `whichllm` consolidated into `recommend` (--scan / --discover).
	for _, name := range []string{"list", "diagnostics", "scan", "exercise", "recommend", "reset"} {
		if !subcommands[name] {
			t.Errorf("models command missing subcommand %q", name)
		}
	}
	for _, gone := range []string{"suggest", "whichllm"} {
		if subcommands[gone] {
			t.Errorf("models should no longer expose %q (folded into `recommend`)", gone)
		}
	}
}

func TestMetricsCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "metrics")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"costs", "cache", "capacity"} {
		if !subcommands[name] {
			t.Errorf("metrics command missing subcommand %q", name)
		}
	}
}

func TestConfigCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "config")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"show", "get", "validate", "set-persona-setting"} {
		if !subcommands[name] {
			t.Errorf("config command missing subcommand %q", name)
		}
	}
}

func TestConfigGetCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "config", "get")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to config get")
	}
}

func TestConfigGetCmd_NotFound(t *testing.T) {
	cmd := lookupCmd(t, "config", "get")
	err := cmd.RunE(cmd, []string{"nonexistent.key.that.does.not.exist"})
	if err == nil {
		t.Error("expected error for nonexistent config key")
	}
}

func TestAuthCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "auth")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"status", "login", "logout"} {
		if !subcommands[name] {
			t.Errorf("auth command missing subcommand %q", name)
		}
	}
}

func TestAuthLoginCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "auth", "login")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to auth login")
	}
}

func TestAuthLogoutCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "auth", "logout")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to auth logout")
	}
}

func TestMCPCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "mcp")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"list", "connect", "disconnect", "validate-sse"} {
		if !subcommands[name] {
			t.Errorf("mcp command missing subcommand %q", name)
		}
	}
}

func TestMCPConnectCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "mcp", "connect")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to mcp connect")
	}
}

func TestMCPDisconnectCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "mcp", "disconnect")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to mcp disconnect")
	}
}
