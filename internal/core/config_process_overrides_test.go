package core

import (
	"os"
	"path/filepath"
	"testing"
)

// KOP-437: the daemon boots with env and flag overrides (ROBOTICUS_API_KEY, --port, --bind),
// but every hot reload re-parsed the file alone, so the first file edit silently dropped
// them: the API key fell back to the file value (or to none) while the operator still
// believed the env key applied. Overrides are process facts, so they must hold on every
// lifecycle parse, not only at boot.
func TestParseFileForLifecycle_ReappliesProcessOverrides(t *testing.T) {
	t.Cleanup(func() { SetProcessConfigOverrides(nil) })

	path := filepath.Join(t.TempDir(), "roboticus.toml")
	writeOverrideTestConfig(t, path, `
[server]
port = 7000
api_key = "file-key"

[providers.ollama]
url = "http://127.0.0.1:11434"
tier = "local"
`)

	SetProcessConfigOverrides(map[string]string{
		"server.port":          "9999",
		"server.api_key":       "env-key",
		"providers.ollama.url": "http://10.0.0.5:11434",
	})

	cfg, err := packageParser.ParseFileForLifecycle(path)
	if err != nil {
		t.Fatalf("ParseFileForLifecycle: %v", err)
	}
	if cfg.Server.Port != 9999 {
		t.Errorf("server.port = %d, want the flag override 9999", cfg.Server.Port)
	}
	if cfg.Server.APIKey != "env-key" {
		t.Errorf("server.api_key = %q, want the env override", cfg.Server.APIKey)
	}
	p := cfg.Providers["ollama"]
	if p.URL != "http://10.0.0.5:11434" {
		t.Errorf("providers.ollama.url = %q, want the override", p.URL)
	}
	// Setting one field of a map entry must not zero its siblings.
	if p.Tier != "local" {
		t.Errorf("providers.ollama.tier = %q, want the file value kept", p.Tier)
	}
}

// Read-modify-write callers (config patch, model remove) load the file, change it and
// write it back. If they saw overrides, an env-only API key would be persisted into the
// file. So the plain file load must stay override-free.
func TestLoadConfigFromFile_DoesNotApplyProcessOverrides(t *testing.T) {
	t.Cleanup(func() { SetProcessConfigOverrides(nil) })

	path := filepath.Join(t.TempDir(), "roboticus.toml")
	writeOverrideTestConfig(t, path, "[server]\nport = 7000\n")
	SetProcessConfigOverrides(map[string]string{"server.port": "9999"})

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("LoadConfigFromFile: %v", err)
	}
	if cfg.Server.Port != 7000 {
		t.Errorf("server.port = %d, want the file value 7000 (no overrides on the write path)", cfg.Server.Port)
	}
}

// An override value that cannot be parsed for its field is an operator error. It must
// fail the load loudly, not silently keep the file value.
func TestParseFileForLifecycle_RejectsUnparsableOverride(t *testing.T) {
	t.Cleanup(func() { SetProcessConfigOverrides(nil) })

	path := filepath.Join(t.TempDir(), "roboticus.toml")
	writeOverrideTestConfig(t, path, "[server]\nport = 7000\n")
	SetProcessConfigOverrides(map[string]string{"server.port": "not-a-port"})

	if _, err := packageParser.ParseFileForLifecycle(path); err == nil {
		t.Fatal("ParseFileForLifecycle accepted an unparsable server.port override")
	}
}

func writeOverrideTestConfig(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), ConfigFilePerm); err != nil {
		t.Fatal(err)
	}
}
