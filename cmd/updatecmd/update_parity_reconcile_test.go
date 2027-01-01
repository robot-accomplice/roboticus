// Code organization: test file split by responsibility (~500-line cap).
package updatecmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

func TestReconcileUpdateState_RecoversExistingLocalInstall(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	configPath := filepath.Join(home, ".roboticus", "roboticus.toml")
	providersPath := filepath.Join(home, ".roboticus", "providers.toml")
	skillsDir := filepath.Join(home, ".roboticus", "skills")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	providersBody := "[providers.openai]\nurl = \"https://api.openai.com\"\n"
	if err := os.WriteFile(providersPath, []byte(providersBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillBody := "# Hello\n"
	if err := os.WriteFile(filepath.Join(skillsDir, "hello.md"), []byte(skillBody), 0o600); err != nil {
		t.Fatal(err)
	}

	state, repaired, err := reconcileUpdateState(configPath, "v1.0.6")
	if err != nil {
		t.Fatalf("reconcileUpdateState: %v", err)
	}
	if !repaired {
		t.Fatal("expected reconcileUpdateState to repair missing updater state")
	}
	if state.BinaryVersion != "1.0.6" {
		t.Fatalf("binary version = %q", state.BinaryVersion)
	}
	if state.InstalledContent.Providers == nil {
		t.Fatal("expected providers record to be synthesized")
	}
	if state.InstalledContent.Providers.SHA256 != BytesSHA256([]byte(providersBody)) {
		t.Fatalf("provider hash mismatch: %q", state.InstalledContent.Providers.SHA256)
	}
	if state.InstalledContent.Skills == nil {
		t.Fatal("expected skills record to be synthesized")
	}
	if state.InstalledContent.Skills.Files["hello.md"] != BytesSHA256([]byte(skillBody)) {
		t.Fatalf("skill hash mismatch: %#v", state.InstalledContent.Skills.Files)
	}

	saved, err := loadUpdateState()
	if err != nil {
		t.Fatalf("loadUpdateState: %v", err)
	}
	if saved.BinaryVersion != "1.0.6" {
		t.Fatalf("saved binary version = %q", saved.BinaryVersion)
	}
}

func TestReconcileUpdateState_RepairsIncompleteExistingState(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	configPath := filepath.Join(home, ".roboticus", "roboticus.toml")
	providersPath := filepath.Join(home, ".roboticus", "providers.toml")
	skillsDir := filepath.Join(home, ".roboticus", "skills")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	providersBody := "[providers.openai]\nurl = \"https://api.openai.com\"\n"
	if err := os.WriteFile(providersPath, []byte(providersBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillBody := "# Hello\n"
	if err := os.WriteFile(filepath.Join(skillsDir, "hello.md"), []byte(skillBody), 0o600); err != nil {
		t.Fatal(err)
	}

	incomplete := updateState{
		InstalledContent: installedContent{
			Providers: &contentRecord{Version: "unknown"},
			Skills:    &skillsRecord{Version: "unknown"},
		},
	}
	if err := saveUpdateState(incomplete); err != nil {
		t.Fatalf("saveUpdateState: %v", err)
	}

	state, repaired, err := reconcileUpdateState(configPath, "v1.0.6")
	if err != nil {
		t.Fatalf("reconcileUpdateState: %v", err)
	}
	if !repaired {
		t.Fatal("expected reconcileUpdateState to repair incomplete updater state")
	}
	if state.RegistryURL == "" {
		t.Fatal("expected registry URL to be repaired")
	}
	if state.InstalledContent.Providers == nil || state.InstalledContent.Providers.SHA256 != BytesSHA256([]byte(providersBody)) {
		t.Fatalf("provider record not repaired: %#v", state.InstalledContent.Providers)
	}
	if state.InstalledContent.Skills == nil || state.InstalledContent.Skills.Files["hello.md"] != BytesSHA256([]byte(skillBody)) {
		t.Fatalf("skills record not repaired: %#v", state.InstalledContent.Skills)
	}
}

func TestLoadUpdateState_UsesLegacyHyphenatedPath(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	if err := os.MkdirAll(filepath.Join(home, ".roboticus"), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyState := updateState{
		BinaryVersion: "1.0.5",
		LastCheck:     "2026-04-01T00:00:00Z",
		RegistryURL:   "https://example.com/registry/manifest.json",
	}
	data, err := json.Marshal(legacyState)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyUpdateStatePath(), data, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := loadUpdateState()
	if err != nil {
		t.Fatalf("loadUpdateState: %v", err)
	}
	if loaded.BinaryVersion != legacyState.BinaryVersion || loaded.RegistryURL != legacyState.RegistryURL {
		t.Fatalf("legacy state not loaded correctly: %#v", loaded)
	}
}

func TestApplySecurityConfigMigrationAddsSectionWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[agent]\nname = \"roboticus\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applySecurityConfigMigration(path); err != nil {
		t.Fatalf("applySecurityConfigMigration: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(after)
	if !strings.Contains(content, "[security]") || !strings.Contains(content, "deny_on_empty_allowlist = true") {
		t.Fatalf("expected security section, got %s", content)
	}
}

func TestBinaryNameCurrentPlatformFormat(t *testing.T) {
	got := binaryName()
	want := "roboticus-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		want += ".exe"
	}
	if got != want {
		t.Fatalf("binaryName() = %q, want %q", got, want)
	}
}
