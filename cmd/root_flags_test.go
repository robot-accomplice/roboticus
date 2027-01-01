package cmd

import (
	"testing"

	"roboticus/internal/core"
)

// KOP-437: the daemon re-decodes the file on every hot reload. A --api-key flag or a
// ROBOTICUS_* env value that only viper knew about was lost on the first reload, so the
// running daemon silently fell back to the file's value. processConfigOverrides carries
// both into the effective config, with viper's precedence: flag over env over file.
func TestProcessConfigOverrides_FlagBeatsEnvAndReachesLoadConfig(t *testing.T) {
	isolateInitConfig(t)
	t.Setenv("ROBOTICUS_API_KEY", "env-key")
	t.Setenv("ROBOTICUS_SERVER.BIND", "10.0.0.7")

	flag := rootCmd.PersistentFlags().Lookup("api-key")
	oldValue := flag.Value.String()
	t.Cleanup(func() {
		_ = flag.Value.Set(oldValue)
		flag.Changed = false
		core.SetProcessConfigOverrides(nil)
	})
	if err := rootCmd.PersistentFlags().Set("api-key", "flag-key"); err != nil {
		t.Fatalf("set --api-key: %v", err)
	}

	overrides := processConfigOverrides()
	if got := overrides["server.api_key"]; got != "flag-key" {
		t.Fatalf("server.api_key override = %q, want the --api-key flag value over ROBOTICUS_API_KEY", got)
	}
	if got := overrides["server.bind"]; got != "10.0.0.7" {
		t.Fatalf("server.bind override = %q, want the ROBOTICUS_SERVER.BIND env value", got)
	}

	core.SetProcessConfigOverrides(overrides)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Server.APIKey != "flag-key" {
		t.Errorf("loaded server.api_key = %q, want the flag value: the override did not reach the effective config", cfg.Server.APIKey)
	}
	if cfg.Server.Bind != "10.0.0.7" {
		t.Errorf("loaded server.bind = %q, want the env value", cfg.Server.Bind)
	}
}
