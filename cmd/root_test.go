package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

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
	// initConfig should not panic even without a config file.
	// It reads from viper, which has defaults.
	initConfig()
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

	oldCfgFile := cfgFile
	cfgFile = configPath
	defer func() { cfgFile = oldCfgFile }()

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

	oldFlagValue := flag.Value.String()
	oldCfgFile := cfgFile
	t.Cleanup(func() {
		_ = flag.Value.Set(oldFlagValue)
		cfgFile = oldCfgFile
	})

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
	t.Setenv("HOME", home)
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

	oldCfgFile := cfgFile
	t.Cleanup(func() {
		cfgFile = oldCfgFile
		rootCmd.SetArgs(nil)
	})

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
