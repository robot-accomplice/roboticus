// Code organization: test file split by responsibility (~500-line cap).
package cmd

import (
	"testing"
)

func TestProfileCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "profile")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"list", "create", "switch", "delete"} {
		if !subcommands[name] {
			t.Errorf("profile command missing subcommand %q", name)
		}
	}
}

func TestProfileCreateCmd_RequiresArg(t *testing.T) {
	cmd := lookupCmd(t, "profile", "create")
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error when no args provided to profile create")
	}
}

func TestServiceCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "service")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"install", "uninstall", "start", "stop", "restart", "status"} {
		if !subcommands[name] {
			t.Errorf("service command missing subcommand %q", name)
		}
	}
}

func TestWalletCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "wallet")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"balance", "address"} {
		if !subcommands[name] {
			t.Errorf("wallet command missing subcommand %q", name)
		}
	}
}

func TestSkillsCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "skills")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"list", "reload", "catalog"} {
		if !subcommands[name] {
			t.Errorf("skills command missing subcommand %q", name)
		}
	}
}

func TestKeystoreCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "keystore")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"status", "list", "set", "get", "remove", "import", "rekey"} {
		if !subcommands[name] {
			t.Errorf("keystore command missing subcommand %q", name)
		}
	}
}

func TestPluginsCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "plugins")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"list", "info", "install", "uninstall", "enable", "disable", "search", "pack"} {
		if !subcommands[name] {
			t.Errorf("plugins command missing subcommand %q", name)
		}
	}
}

func TestUpdateCmd_SubcommandRegistration(t *testing.T) {
	cmd := lookupCmd(t, "update")
	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	for _, name := range []string{"check", "all", "binary"} {
		if !subcommands[name] {
			t.Errorf("update command missing subcommand %q", name)
		}
	}
}

func TestLogsCmd_Flags(t *testing.T) {
	cmd := lookupCmd(t, "logs")
	f := cmd.Flags().Lookup("lines")
	if f == nil {
		t.Fatal("expected 'lines' flag on logs command")
	}
	if f.DefValue != "50" {
		t.Errorf("expected default lines '50', got %q", f.DefValue)
	}

	f = cmd.Flags().Lookup("level")
	if f == nil {
		t.Fatal("expected 'level' flag on logs command")
	}

	f = cmd.Flags().Lookup("follow")
	if f == nil {
		t.Fatal("expected 'follow' flag on logs command")
	}
}

func TestMechanicCmd_Flags(t *testing.T) {
	cmd := lookupCmd(t, "mechanic")
	f := cmd.Flags().Lookup("repair")
	if f == nil {
		t.Fatal("expected 'repair' flag on mechanic command")
	}
	if f.DefValue != "false" {
		t.Errorf("expected default repair 'false', got %q", f.DefValue)
	}

	subcommands := commandMap(cmd)
	// mechanic is exactly TWO subcommands: `check` (read-only diagnostics across all
	// maintenance domains) and `repair` (apply, with confirmation). The former
	// per-domain subcommands (config-repair, autonomic, workspace, plugins-skills,
	// security), the `fix` alias, and its `--fix` flag were folded into these two.
	if _, ok := subcommands["check"]; !ok {
		t.Error("mechanic command missing 'check' subcommand")
	}
	if sub, ok := subcommands["repair"]; !ok || sub.RunE == nil {
		t.Error("mechanic 'repair' subcommand must exist with a RunE that runs the repair path")
	}
	for _, gone := range []string{"fix", "defrag", "config-repair", "autonomic", "workspace", "plugins-skills", "security"} {
		if _, ok := subcommands[gone]; ok {
			t.Errorf("mechanic should no longer expose the %q subcommand (folded into check/repair)", gone)
		}
	}
	if cmd.Flags().Lookup("fix") != nil {
		t.Error("mechanic should no longer expose the --fix flag alias (fix folded into repair)")
	}
}

func TestIngestCmd_Flags(t *testing.T) {
	cmd := lookupCmd(t, "ingest")
	f := cmd.Flags().Lookup("recursive")
	if f == nil {
		t.Fatal("expected 'recursive' flag on ingest command")
	}
	if f.DefValue != "true" {
		t.Errorf("expected default recursive 'true', got %q", f.DefValue)
	}

	f = cmd.Flags().Lookup("chunk-size")
	if f == nil {
		t.Fatal("expected 'chunk-size' flag on ingest command")
	}
	if f.DefValue != "512" {
		t.Errorf("expected default chunk-size '512', got %q", f.DefValue)
	}

	f = cmd.Flags().Lookup("dry-run")
	if f == nil {
		t.Fatal("expected 'dry-run' flag on ingest command")
	}
}

func TestAdminStatsCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := lookupCmd(t, "admin", "stats")
	err := cmd.RunE(cmd, nil)
	if err != nil {
		t.Fatalf("admin stats: %v", err)
	}
}

// Tests that were referencing updatecmd internal functions have been moved
// to cmd/updatecmd/update_parity_test.go where they belong.
// TestNormalizeVersion and TestDownloadFile_* live there now.
func TestNormalizeVersion_ViaRoot(t *testing.T) {
	// This is a structural validation - version command exists and runs.
	cmd := lookupCmd(t, "version")
	if cmd == nil {
		t.Fatal("version command not found")
	}
}

// TestSubcommands_NoUnusedImports was removed: its body was two discarded expressions
// (`_ = strings.TrimSpace("ok")`) that referenced nothing in this package. Unused imports are a
// COMPILE error in Go, so the guarantee its name claimed is one the toolchain already provides.
