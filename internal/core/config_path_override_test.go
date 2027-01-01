package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A non-default instance (a dev daemon, --config, ROBOTICUS_CONFIG, or --profile) records
// the config file it loaded via SetConfigFilePathOverride. A config WRITE must then land
// in THAT file, never the hardcoded ~/.roboticus default — that leak let a dev daemon
// mutate the production config (it wrote a chat-host pin into ~/.roboticus on 2026-06-22).
func TestApplyConfigPatch_HonorsConfigFilePathOverride(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	setHome(t, home)                // Windows: os.UserHomeDir reads %USERPROFILE%, not $HOME
	defaultPath := ConfigFilePath() // no override yet -> <home>/.roboticus/roboticus.toml

	instanceDir := t.TempDir()
	instancePath := filepath.Join(instanceDir, "roboticus.toml")
	if err := os.WriteFile(instancePath, []byte("[wallet]\nchain_id = 8453\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetConfigFilePathOverride(instancePath)
	t.Cleanup(func() { SetConfigFilePathOverride("") })

	if got := ConfigFilePath(); got != instancePath {
		t.Fatalf("ConfigFilePath() = %q, want override %q", got, instancePath)
	}

	patch := map[string]any{
		"wallet": map[string]any{
			"chain_id":             uint64(1),
			"rpc_url":              "https://instance.example/rpc",
			"usdc_address":         "0xUSDC",
			"balance_poll_seconds": 30,
		},
	}
	written, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	if err != nil {
		t.Fatalf("apply patch: %v", err)
	}
	if written != instancePath {
		t.Fatalf("patch wrote to %q, want the running instance's config %q", written, instancePath)
	}
	b, err := os.ReadFile(instancePath)
	if err != nil || !strings.Contains(string(b), "instance.example") {
		t.Fatalf("instance config did not receive the patch: err=%v body=%s", err, b)
	}
	if _, err := os.Stat(defaultPath); err == nil {
		t.Fatalf("default config %q was written despite the override — the cross-instance leak is NOT fixed", defaultPath)
	}
}

// Clearing the override restores the default path so single-instance users (the common
// case, no override) are completely unaffected.
func TestConfigFilePath_FallsBackToDefaultWhenNoOverride(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	setHome(t, home) // Windows: os.UserHomeDir reads %USERPROFILE%, not $HOME
	SetConfigFilePathOverride("")
	want := filepath.Join(home, ".roboticus", "roboticus.toml")
	if got := ConfigFilePath(); got != want {
		t.Fatalf("ConfigFilePath() = %q, want default %q", got, want)
	}
}
