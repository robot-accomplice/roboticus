// Code organization: test file split by responsibility (~500-line cap).

package core

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// config.go — LoadConfigFromFile, MarshalTOML, Validate branches, env alias
// ---------------------------------------------------------------------------

// A missing config file must be reported as an ERROR, not silently answered with defaults.
//
// This test previously asserted the OPPOSITE (nonexistent => defaults, nil error), which let any
// caller act on a fabricated config while believing it had read the operator's. The sharpest
// consequence is a silent security-posture swap: a reader handed a non-resolving path gets
// the filesystem allowlist / sandbox limits / agency authority at DEFAULTS and proceeds as though
// the operator chose them.
//
// A loader must never answer "the config is missing" by inventing one. Only a caller can know
// whether seeding is legitimate, so only a caller may ask for it (LoadConfigOrSeed).
func TestLoadConfigFromFile_NonexistentFailsClosed(t *testing.T) {
	_, err := LoadConfigFromFile("/nonexistent/path/roboticus.toml")
	if err == nil {
		t.Fatal("nonexistent config returned nil error: callers cannot distinguish first-run from " +
			"a bad path, and a Load->Write round-trip will shred the real config")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want it to wrap ErrNotFound so callers can opt into seeding", err)
	}
}

// LoadConfigOrSeed is the EXPLICIT opt-in: a caller that has decided seeding is correct still gets
// normalized defaults. This keeps genuine first-run paths working without arming every other caller.
func TestLoadConfigOrSeed_NonexistentReturnsDefaults(t *testing.T) {
	cfg, err := LoadConfigOrSeed("/nonexistent/path/roboticus.toml")
	if err != nil {
		t.Fatalf("explicit seed opt-in should succeed, got err: %v", err)
	}
	if cfg.Agent.Name != "roboticus" {
		t.Errorf("agent.name = %q, want roboticus", cfg.Agent.Name)
	}
	if cfg.Server.Port != DefaultServerPort {
		t.Errorf("server.port = %d, want %d", cfg.Server.Port, DefaultServerPort)
	}
}

// Contract test for the load-A / write-B round-trip.
//
// Every config writer in the tree today loads and writes the SAME path, where a missing file means
// "create it" and no data is at risk. This test pins the contract for the shape that is NOT safe:
// a writer that loads one path and writes another must not be handed fabricated defaults it can
// then persist over a real config. It guards the seam rather than a known incident -- it is not
// evidence for the cause of any particular config loss.
func TestConfigRoundTrip_MissingPathCannotShredRealConfig(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "roboticus.toml")
	const operatorConfig = "[agent]\nname = \"roboticus\"\n\n[security]\nprotected_paths = [\"/etc\"]\n"
	if err := os.WriteFile(real, []byte(operatorConfig), ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	// A writer aimed at a path that does not resolve (the wrong-path bug), following the standard
	// Go idiom of aborting on error.
	wrongPath := filepath.Join(dir, "does-not-exist", "roboticus.toml")
	cfg, err := LoadConfigFromFile(wrongPath)
	if err == nil {
		// The old behavior: no error, so the writer proceeds and shreds a real config.
		data, mErr := MarshalTOML(&cfg)
		if mErr != nil {
			t.Fatal(mErr)
		}
		if wErr := os.WriteFile(real, data, ConfigFilePerm); wErr != nil {
			t.Fatal(wErr)
		}
	}

	got, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != operatorConfig {
		t.Fatalf("operator config was overwritten by a writer aimed at a missing path\n got: %q\nwant: %q",
			got, operatorConfig)
	}
}

func TestLoadConfigFromFile_ValidTOML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	content := `
[agent]
name = "test-agent"
id = "test-id"

[server]
port = 9999

[models]
primary = "gpt-4"
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("valid TOML should parse: %v", err)
	}
	if cfg.Agent.Name != "test-agent" {
		t.Errorf("agent.name = %q, want test-agent", cfg.Agent.Name)
	}
	if cfg.Server.Port != 9999 {
		t.Errorf("server.port = %d, want 9999", cfg.Server.Port)
	}
}

func TestLoadConfigFromFile_InvalidTOML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(path, []byte("{{invalid toml"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadConfigFromFile(path)
	if err == nil {
		t.Error("invalid TOML should return error")
	}
}

func TestLoadConfigFromFile_WorkingBudgetPctOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")

	// First, marshal a config with WorkingBudgetPct set to find the correct TOML key.
	cfg := DefaultConfig()
	cfg.Memory.WorkingBudgetPct = 50
	cfg.Memory.EpisodicBudget = 20
	cfg.Memory.SemanticBudget = 10
	cfg.Memory.ProceduralBudget = 10
	cfg.Memory.RelationshipBudget = 10
	data, err := MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// WorkingBudgetPct should override WorkingBudget.
	if loaded.Memory.WorkingBudget != 50 {
		t.Errorf("working_budget should be overridden by working_budget_pct, got %f", loaded.Memory.WorkingBudget)
	}
}

func TestMarshalTOML(t *testing.T) {
	cfg := DefaultConfig()
	data, err := MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if len(data) == 0 {
		t.Error("marshaled data should not be empty")
	}
	// Should be valid TOML that we can round-trip.
	if !strings.Contains(string(data), "roboticus") {
		t.Error("marshaled TOML should contain agent name")
	}
}

// ---------------------------------------------------------------------------
// config.go — NormalizePaths
// ---------------------------------------------------------------------------

func TestNormalizePaths_ExpandsTilde(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Database.Path = "~/data/test.db"
	cfg.Agent.Workspace = "~/workspace"
	cfg.Server.LogDir = "~/logs"
	cfg.Skills.Directory = "~/skills"
	cfg.Wallet.Path = "~/wallet.enc"
	cfg.Plugins.Dir = "~/plugins"
	cfg.Personality.OSPath = "~/os.toml"
	cfg.Personality.FirmwarePath = "~/firmware.toml"
	cfg.Personality.OperatorPath = "~/operator.toml"
	cfg.Knowledge.SourcesDir = "~/knowledge"
	cfg.Obsidian.VaultPath = "~/vault"
	cfg.Daemon.PIDFile = "~/daemon.pid"
	cfg.Security.AllowedPaths = []string{"~/allowed"}
	cfg.Security.ProtectedPaths = []string{"~/protected"}
	cfg.Security.ScriptAllowedPaths = []string{"~/scripts"}

	cfg.NormalizePaths()

	home := os.Getenv("HOME")
	if home == "" {
		t.Skip("HOME not set")
	}

	assertNoTilde := func(name, val string) {
		t.Helper()
		if strings.HasPrefix(val, "~") {
			t.Errorf("%s should not start with ~, got %q", name, val)
		}
		if !strings.HasPrefix(val, home) {
			t.Errorf("%s should start with home dir, got %q", name, val)
		}
	}

	assertNoTilde("Database.Path", cfg.Database.Path)
	assertNoTilde("Agent.Workspace", cfg.Agent.Workspace)
	assertNoTilde("Server.LogDir", cfg.Server.LogDir)
	assertNoTilde("Skills.Directory", cfg.Skills.Directory)
	assertNoTilde("Wallet.Path", cfg.Wallet.Path)
	assertNoTilde("Plugins.Dir", cfg.Plugins.Dir)
	assertNoTilde("Personality.OSPath", cfg.Personality.OSPath)
	assertNoTilde("Personality.FirmwarePath", cfg.Personality.FirmwarePath)
	assertNoTilde("Personality.OperatorPath", cfg.Personality.OperatorPath)
	assertNoTilde("Knowledge.SourcesDir", cfg.Knowledge.SourcesDir)
	assertNoTilde("Obsidian.VaultPath", cfg.Obsidian.VaultPath)
	assertNoTilde("Daemon.PIDFile", cfg.Daemon.PIDFile)
	assertNoTilde("Security.AllowedPaths[0]", cfg.Security.AllowedPaths[0])
	assertNoTilde("Security.ProtectedPaths[0]", cfg.Security.ProtectedPaths[0])
	assertNoTilde("Security.ScriptAllowedPaths[0]", cfg.Security.ScriptAllowedPaths[0])
}

func TestNormalizePaths_MergesScriptAllowedIntoAllowed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Security.AllowedPaths = []string{"/existing"}
	cfg.Security.ScriptAllowedPaths = []string{"/scripts", "/existing"} // /existing is a dup

	cfg.NormalizePaths()

	// Should have /existing and /scripts but not duplicate /existing.
	found := map[string]int{}
	for _, p := range cfg.Security.AllowedPaths {
		found[p]++
	}
	if found["/existing"] != 1 {
		t.Errorf("/existing should appear once, got %d", found["/existing"])
	}
	if found["/scripts"] != 1 {
		t.Errorf("/scripts should be merged in, got %d", found["/scripts"])
	}
}

func TestNormalizePaths_AutoDetectsWorkspaceObsidianVault(t *testing.T) {
	workspace := t.TempDir()
	vault := filepath.Join(workspace, "Vault")
	if err := os.MkdirAll(filepath.Join(vault, ".obsidian"), 0755); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}

	cfg := DefaultConfig()
	cfg.Agent.Workspace = workspace
	cfg.Obsidian.Enabled = true
	cfg.Obsidian.VaultPath = ""

	cfg.NormalizePaths()

	if cfg.Obsidian.VaultPath != vault {
		t.Fatalf("vault path = %q, want %q", cfg.Obsidian.VaultPath, vault)
	}
	found := false
	for _, path := range cfg.Security.AllowedPaths {
		if path == vault {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("detected workspace vault should be added to allowed paths")
	}
}

func TestNormalizePaths_NoTildeNoChange(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Database.Path = "/absolute/path/test.db"
	cfg.NormalizePaths()
	if cfg.Database.Path != "/absolute/path/test.db" {
		t.Errorf("absolute path should not change, got %q", cfg.Database.Path)
	}
}

// ---------------------------------------------------------------------------
// config.go — ConfigDir, ConfigFilePath
// ---------------------------------------------------------------------------

func TestConfigDir(t *testing.T) {
	dir := ConfigDir()
	if dir == "" {
		t.Error("ConfigDir should not be empty")
	}
	if !strings.HasSuffix(dir, ".roboticus") {
		t.Errorf("ConfigDir should end with .roboticus, got %q", dir)
	}
}

func TestConfigFilePath(t *testing.T) {
	path := ConfigFilePath()
	if !strings.HasSuffix(path, "roboticus.toml") {
		t.Errorf("ConfigFilePath should end with roboticus.toml, got %q", path)
	}
}

// ---------------------------------------------------------------------------
// config.go — expandTilde
// ---------------------------------------------------------------------------

func TestExpandTilde(t *testing.T) {
	home := os.Getenv("HOME")
	if home == "" {
		t.Skip("HOME not set")
	}

	result := expandTilde("~/test")
	expected := filepath.Join(home, "test")
	if result != expected {
		t.Errorf("expandTilde(~/test) = %q, want %q", result, expected)
	}

	result = expandTilde("/absolute")
	if result != "/absolute" {
		t.Errorf("expandTilde(/absolute) = %q, want /absolute", result)
	}

	result = expandTilde("")
	if result != "" {
		t.Errorf("expandTilde('') = %q, want empty", result)
	}
}

// ---------------------------------------------------------------------------
// config.go — LoadConfigFromFile with unreadable file
// ---------------------------------------------------------------------------

func TestLoadConfigFromFile_Unreadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ACL semantics do not make chmod(0000) a reliable unreadable-file fixture")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "unreadable.toml")
	if err := os.WriteFile(path, []byte("[agent]\nname = \"test\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// Make it unreadable.
	if err := os.Chmod(path, 0000); err != nil {
		t.Skip("cannot change file permissions on this OS")
	}
	defer func() { _ = os.Chmod(path, 0644) }()

	_, err := LoadConfigFromFile(path)
	if err == nil {
		t.Error("unreadable file should return error")
	}
}

// ---------------------------------------------------------------------------
// config.go — MarshalTOML error path via mock
// ---------------------------------------------------------------------------

func TestMarshalTOML_RoundTrip(t *testing.T) {
	cfg := DefaultConfig()
	data, err := MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	// Should be able to unmarshal back.
	var cfg2 Config
	if err := tomlUnmarshal(data, &cfg2); err != nil {
		t.Fatalf("round-trip unmarshal: %v", err)
	}
	if cfg2.Agent.Name != cfg.Agent.Name {
		t.Errorf("round-trip agent.name = %q, want %q", cfg2.Agent.Name, cfg.Agent.Name)
	}
}
