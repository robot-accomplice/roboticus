package cmd

import (
	"roboticus/internal/core"
	"roboticus/internal/testutil"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// isolateInitConfig undoes the process-wide config state that initConfig records: the
// cfgFile and --config flag inputs, the loaded config path override, and the profile
// instance root. Without it, a later test resolves core.ConfigDir() inside this test's
// temp dir. Call it in every test that runs initConfig, directly or through rootCmd.Execute.
func isolateInitConfig(t testing.TB) {
	t.Helper()
	configFlag := rootCmd.PersistentFlags().Lookup("config")
	oldFlagValue := configFlag.Value.String()
	oldCfgFile := cfgFile
	t.Cleanup(func() {
		cfgFile = oldCfgFile
		_ = configFlag.Value.Set(oldFlagValue)
		core.SetConfigFilePathOverride("")
		core.SetInstanceConfigDir("")
	})
}

func TestLoadConfig_Default(t *testing.T) {
	// loadConfig should return a valid default config even without a config file.
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Server.Port == 0 {
		t.Error("expected non-zero port in default config")
	}
}

func TestInitConfig_NoFile(t *testing.T) {
	// With no config file, initConfig must still leave a USABLE configuration -- that is the whole
	// point of the viper defaults it relies on. "Did not panic" would pass for an initConfig that
	// left every setting empty, which is a daemon that boots with no database path and no log dir.
	isolateInitConfig(t)
	initConfig()

	for _, key := range []string{"database.path", "server.log_dir"} {
		if strings.TrimSpace(viper.GetString(key)) == "" {
			t.Errorf("%s is empty after initConfig with no config file: the default was not applied", key)
		}
	}
}

func TestInitConfig_WithFile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "roboticus.toml")
	content := `[server]
port = 4444
`
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	isolateInitConfig(t)
	cfgFile = configPath

	initConfig()
}

func TestRootCmd_PersistentFlags(t *testing.T) {
	f := rootCmd.PersistentFlags().Lookup("config")
	if f == nil {
		t.Fatal("expected 'config' persistent flag")
	}

	f = rootCmd.PersistentFlags().Lookup("port")
	if f == nil {
		t.Fatal("expected 'port' persistent flag")
	}

	f = rootCmd.PersistentFlags().Lookup("bind")
	if f == nil {
		t.Fatal("expected 'bind' persistent flag")
	}
}

func TestRootCmd_ConfigFlagFeedsSharedConfigPath(t *testing.T) {
	flag := rootCmd.PersistentFlags().Lookup("config")
	if flag == nil {
		t.Fatal("expected 'config' persistent flag")
	}

	isolateInitConfig(t)

	explicitPath := filepath.Join(t.TempDir(), "isolated.toml")
	if err := flag.Value.Set(explicitPath); err != nil {
		t.Fatalf("set config flag: %v", err)
	}

	if got := viper.GetString("config"); got != explicitPath {
		t.Fatalf("shared config path key = %q; want explicit --config path %q", got, explicitPath)
	}
}

func TestConfigSetWithRootConfigFlagDoesNotWriteHomeDefault(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_CONFIG", "")

	homeConfig := filepath.Join(home, ".roboticus", "roboticus.toml")
	if err := os.MkdirAll(filepath.Dir(homeConfig), 0o700); err != nil {
		t.Fatalf("create home config dir: %v", err)
	}
	if err := os.WriteFile(homeConfig, []byte("[models]\nprimary = 'home'\n"), 0o600); err != nil {
		t.Fatalf("write home config fixture: %v", err)
	}

	explicitConfig := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(explicitConfig, []byte("[models]\nprimary = 'explicit'\n"), 0o600); err != nil {
		t.Fatalf("write explicit config fixture: %v", err)
	}

	isolateInitConfig(t)
	t.Cleanup(func() { rootCmd.SetArgs(nil) })

	rootCmd.SetArgs([]string{"--config", explicitConfig, "config", "set", "models.primary", "new"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("config set through root command: %v", err)
	}

	explicitRaw, err := os.ReadFile(explicitConfig)
	if err != nil {
		t.Fatalf("read explicit config: %v", err)
	}
	if !strings.Contains(string(explicitRaw), "primary = 'new'") {
		t.Fatalf("explicit config was not updated:\n%s", explicitRaw)
	}

	homeRaw, err := os.ReadFile(homeConfig)
	if err != nil {
		t.Fatalf("read home config: %v", err)
	}
	if strings.Contains(string(homeRaw), "primary = 'new'") {
		t.Fatalf("home default config was mutated despite explicit --config:\n%s", homeRaw)
	}
}

func TestRootCmd_Name(t *testing.T) {
	if rootCmd.Name() != "roboticus" {
		t.Errorf("expected root command name 'roboticus', got %q", rootCmd.Name())
	}
}

func TestIsDaemonInvocation(t *testing.T) {
	saved := os.Args
	defer func() { os.Args = saved }()

	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"roboticus", "serve"}, true},
		{[]string{"roboticus", "serve", "--config", "/x.toml"}, true},
		{[]string{"roboticus", "daemon", "status"}, false},
		{[]string{"roboticus", "models", "list"}, false},
		{[]string{"roboticus"}, false},
	}
	for _, tc := range cases {
		os.Args = tc.args
		if got := isDaemonInvocation(); got != tc.want {
			t.Errorf("isDaemonInvocation(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

// TestOwnsTerminal pins the leak fix: the TUI owns the terminal for its whole
// session, so it MUST be classified alongside the daemon as a process whose
// operational logs are routed to the file sink (never stderr, which the TUI
// renders into its viewport). One-shot CLI commands must NOT be classified that
// way — they keep stderr and run quiet. If this regresses, log lines escape
// into the full-screen TUI again.
func TestOwnsTerminal(t *testing.T) {
	saved := os.Args
	defer func() { os.Args = saved }()

	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"roboticus", "serve"}, true},
		{[]string{"roboticus", "tui"}, true},
		{[]string{"roboticus", "tui", "--config", "/x.toml"}, true},
		{[]string{"roboticus", "models", "list"}, false},
		{[]string{"roboticus", "daemon", "status"}, false},
		{[]string{"roboticus"}, false},
	}
	for _, tc := range cases {
		os.Args = tc.args
		if got := ownsTerminal(); got != tc.want {
			t.Errorf("ownsTerminal(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

// TestShouldRouteLogsToFile_RequiresLiveTerminal pins the regression fix: routing
// logs to the file sink must require an ACTUAL terminal, not merely a daemon
// invocation. Under `go test`, stderr is a pipe (not a char device), so even
// `serve` must keep logs on stderr — the behavior a captured-serve consumer (the
// soak harness, launchd, `serve | tee`) depends on to see operational logs. The
// previous code diverted to the file purely on ownsTerminal(), stripping logs from
// every non-TTY consumer (it broke the soak's bundled-sidecar-bind detection).
func TestShouldRouteLogsToFile_RequiresLiveTerminal(t *testing.T) {
	saved := os.Args
	defer func() { os.Args = saved }()

	// In the test harness stderr is not a live terminal.
	if stderrIsTerminal() {
		t.Skip("stderr is a live terminal in this environment; the non-TTY routing path cannot be exercised here")
	}

	os.Args = []string{"roboticus", "serve"}
	if ownsTerminal() != true {
		t.Fatal("precondition: serve must own the terminal (drives log level)")
	}
	if shouldRouteLogsToFile() {
		t.Error("captured (non-TTY) serve must NOT divert logs to the file sink — the consumer needs them on stderr")
	}
}
