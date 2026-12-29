package cmd

import (
	"testing"

	"github.com/spf13/cobra"
)

// commandMap returns a name->command map for all children of the given command.
func commandMap(cmd *cobra.Command) map[string]*cobra.Command {
	m := make(map[string]*cobra.Command)
	for _, sub := range cmd.Commands() {
		m[sub.Name()] = sub
	}
	return m
}

// findCmd looks up a top-level command by name on rootCmd.
func findCmd(t *testing.T, name string) *cobra.Command {
	t.Helper()
	for _, sub := range rootCmd.Commands() {
		if sub.Name() == name {
			return sub
		}
	}
	t.Fatalf("top-level command %q not found", name)
	return nil
}

// TestCLI_GlobalFlags verifies all global persistent flags exist on rootCmd.
func TestCLI_GlobalFlags(t *testing.T) {
	flags := []struct {
		name      string
		shorthand string
	}{
		{"config", "c"},
		{"port", ""},
		{"bind", ""},
		{"url", ""},
		{"profile", ""},
		{"color", ""},
		{"theme", ""},
		{"no-draw", ""},
		{"nerdmode", ""},
		{"quiet", ""},
		{"json", ""},
	}

	for _, f := range flags {
		pf := rootCmd.PersistentFlags().Lookup(f.name)
		if pf == nil {
			t.Errorf("missing global persistent flag --%s", f.name)
			continue
		}
		if f.shorthand != "" && pf.Shorthand != f.shorthand {
			t.Errorf("flag --%s: expected shorthand %q, got %q", f.name, f.shorthand, pf.Shorthand)
		}
	}
}

// TestCLI_TopLevelCommands verifies all expected top-level commands are registered.
func TestCLI_TopLevelCommands(t *testing.T) {
	cmds := commandMap(rootCmd)

	expected := []string{
		"serve", "init", "setup", "version",
		"update", "status", "mechanic", "logs", "circuit",
		"sessions", "traces", "memory", "skills", "mcp", "schedule",
		"metrics", "wallet", "auth", "config", "models",
		"plugins", "agents", "agency", "channels", "security", "keystore",
		"migrate", "daemon", "web", "reset", "uninstall",
		"completion", "cron", "profile", "tui", "ingest",
		"admin", "upgrade", "video",
	}

	for _, name := range expected {
		if _, ok := cmds[name]; !ok {
			t.Errorf("root command missing expected top-level command %q", name)
		}
	}
}

// TestCLI_Aliases verifies command aliases are correctly registered.
func TestCLI_Aliases(t *testing.T) {
	tests := []struct {
		cmdName string
		aliases []string
	}{
		{"serve", []string{"start", "run"}},
		{"setup", []string{"onboard"}},
		{"mechanic", nil},
	}

	cmds := commandMap(rootCmd)

	for _, tt := range tests {
		cmd, ok := cmds[tt.cmdName]
		if !ok {
			t.Errorf("command %q not found on rootCmd", tt.cmdName)
			continue
		}
		aliasSet := make(map[string]bool)
		for _, a := range cmd.Aliases {
			aliasSet[a] = true
		}
		for _, want := range tt.aliases {
			if !aliasSet[want] {
				t.Errorf("command %q missing alias %q (has: %v)", tt.cmdName, want, cmd.Aliases)
			}
		}
	}
}

func TestCLI_CommandGroups(t *testing.T) {
	configureRootCommandGroups()
	groups := make(map[string]string)
	for _, group := range rootCmd.Groups() {
		groups[group.ID] = group.Title
	}
	for id, title := range map[string]string{
		cliGroupRuntime:      "Runtime & Operations",
		cliGroupConfig:       "Configuration, Identity & Security",
		cliGroupIntelligence: "Agent Intelligence & Resources",
		cliGroupAutomation:   "Automation & Channels",
		cliGroupAdmin:        "Administration",
		cliGroupHelp:         "Help",
	} {
		if got := groups[id]; got != title {
			t.Fatalf("command group %q = %q, want %q", id, got, title)
		}
	}

	wantCommandGroups := map[string]string{
		"serve":      cliGroupRuntime,
		"daemon":     cliGroupRuntime,
		"config":     cliGroupConfig,
		"keystore":   cliGroupConfig,
		"operator":   cliGroupConfig,
		"models":     cliGroupIntelligence,
		"traces":     cliGroupIntelligence,
		"memory":     cliGroupIntelligence,
		"agency":     cliGroupIntelligence,
		"pack":       cliGroupIntelligence,
		"channels":   cliGroupAutomation,
		"video":      cliGroupAutomation,
		"cron":       cliGroupAutomation,
		"admin":      cliGroupAdmin,
		"metrics":    cliGroupRuntime,
		"migrate":    cliGroupRuntime,
		"reset":      cliGroupRuntime,
		"uninstall":  cliGroupRuntime,
		"update":     cliGroupRuntime,
		"upgrade":    cliGroupRuntime,
		"version":    cliGroupRuntime,
		"completion": cliGroupHelp,
	}
	cmds := commandMap(rootCmd)
	for name, groupID := range wantCommandGroups {
		cmd, ok := cmds[name]
		if !ok {
			t.Fatalf("command %q not registered", name)
		}
		if cmd.GroupID != groupID {
			t.Fatalf("command %q group = %q, want %q", name, cmd.GroupID, groupID)
		}
	}
	for _, cmd := range rootCmd.Commands() {
		if cmd.IsAvailableCommand() && cmd.GroupID == "" {
			t.Fatalf("available root command %q has no help group", cmd.Name())
		}
	}
}

// TestCLI_SubcommandSets verifies expected subcommands exist for each parent command.
func TestCLI_SubcommandSets(t *testing.T) {
	tests := []struct {
		parentName string
		expected   []string
	}{
		{"update", []string{"check", "all", "binary"}},
		{"upgrade", []string{"all"}},
		{"admin", []string{"roster", "models", "subagents", "stats"}},
		{"agency", []string{"status", "evaluate"}},
		{"cron", []string{"list", "create", "delete", "run", "history", "audit-delivery", "repair-delivery"}},
		{"schedule", []string{"list", "create", "delete", "run", "history", "audit-delivery", "repair-delivery"}},
		{"sessions", []string{"list", "show", "delete", "export", "create"}},
		{"traces", []string{"prompt"}},
		{"memory", []string{"working", "episodic", "semantic", "search", "stats"}},
		// v1.0.6: `baseline` consolidated into `exercise` — see
		// cmd/models/models.go modelsExerciseCmd docstring.
		{"models", []string{"list", "diagnostics", "scan", "exercise", "recommend", "remove", "reset"}},
		{"config", []string{"show", "get", "validate", "set-app-setting"}},
		{"auth", []string{"status", "login", "logout"}},
		{"mcp", []string{"list", "connect", "disconnect", "validate-sse"}},
		{"circuit", []string{"status", "reset", "open"}},
		{"channels", []string{"list", "test", "dead-letter"}},
		{"profile", []string{"list", "create", "switch", "delete"}},
		{"metrics", []string{"costs", "cache", "capacity"}},
		{"mechanic", []string{"check", "repair"}},
		{"skills", []string{"list", "reload", "catalog"}},
		{"plugins", []string{"list", "info", "install", "uninstall", "enable", "disable", "search", "pack"}},
		{"keystore", []string{"status", "list", "set", "get", "remove", "import", "rekey"}},
		{"wallet", []string{"balance", "address"}},
		{"service", []string{"install", "uninstall", "start", "stop", "restart", "status", "inflight"}},
		{"daemon", []string{"install", "uninstall", "start", "stop", "restart", "status", "inflight"}},
		{"security", []string{"show", "audit"}},
	}

	for _, tt := range tests {
		parent := findCmd(t, tt.parentName)
		subs := commandMap(parent)
		for _, name := range tt.expected {
			if _, ok := subs[name]; !ok {
				t.Errorf("%s command missing subcommand %q", tt.parentName, name)
			}
		}
	}
}

// TestCLI_UpdateAll verifies both `update all` and `upgrade all` exist.
func TestCLI_UpdateAll(t *testing.T) {
	updateSubs := commandMap(findCmd(t, "update"))
	if _, ok := updateSubs["all"]; !ok {
		t.Error("update command missing 'all' subcommand")
	}

	upgradeSubs := commandMap(findCmd(t, "upgrade"))
	if _, ok := upgradeSubs["all"]; !ok {
		t.Error("upgrade command missing 'all' subcommand")
	}
}

// TestCLI_ScheduleCronAlias verifies both `schedule` and `cron` are registered
// as top-level commands.
func TestCLI_ScheduleCronAlias(t *testing.T) {
	cmds := commandMap(rootCmd)

	if _, ok := cmds["cron"]; !ok {
		t.Error("root command missing 'cron' command")
	}
	if _, ok := cmds["schedule"]; !ok {
		t.Error("root command missing 'schedule' command")
	}
}
