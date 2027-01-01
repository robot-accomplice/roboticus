package appstate

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

const settingsManifest = `[package]
name = "settings-app"
version = "1.0.0"
[[settings]]
key = "linear.team_id"
type = "string"
description = "Linear team"
feature = "linear_sync"
`

func installSettingsApp(t *testing.T) (*core.Config, string) {
	t.Helper()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "manifest.toml"), []byte(settingsManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	res, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: root})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(filepath.Join(res.ProfileDir, "roboticus.toml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return &cfg, res.ProfileDir
}

// The daemon must know the declared settings at start, so install keeps the manifest in the profile dir.
func TestInstallFromDir_KeepsManifestForRuntime(t *testing.T) {
	cfg, profileDir := installSettingsApp(t)
	if _, err := os.Stat(filepath.Join(profileDir, InstalledManifestName)); err != nil {
		t.Fatalf("manifest not copied into profile: %v", err)
	}
	decls, err := LoadInstalledSettings(cfg)
	if err != nil {
		t.Fatalf("load installed settings: %v", err)
	}
	if len(decls) != 1 || decls[0].Key != "linear.team_id" || decls[0].Feature != "linear_sync" {
		t.Fatalf("unexpected decls: %#v", decls)
	}
}

// A profile with no kept manifest (installed before this feature, or not app-based) declares nothing.
func TestLoadInstalledSettings_MissingManifestMeansNoSettings(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(t.TempDir(), "roboticus.db")
	decls, err := LoadInstalledSettings(&cfg)
	if err != nil || len(decls) != 0 {
		t.Fatalf("want no decls and no error, got %v, %v", decls, err)
	}
}

// A kept manifest that no longer parses must be loud, not silently read as "no settings".
func TestLoadInstalledSettings_CorruptManifestIsAnError(t *testing.T) {
	cfg, profileDir := installSettingsApp(t)
	if err := os.WriteFile(filepath.Join(profileDir, InstalledManifestName), []byte("not = [toml"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInstalledSettings(cfg); err == nil {
		t.Fatal("corrupt manifest was read as no settings")
	}
}

func TestNewFeatureGate_ReflectsInstalledManifest(t *testing.T) {
	cfg, _ := installSettingsApp(t)
	store := testutil.TempStore(t)
	gate, err := NewFeatureGate(store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := gate.FeatureReady(context.Background(), "linear_sync")
	if err != nil || len(missing) != 1 || missing[0] != "linear.team_id" {
		t.Fatalf("want linear.team_id missing, got %v, %v", missing, err)
	}
	decls, _ := LoadInstalledSettings(cfg)
	if err := configstate.SetAppSetting(context.Background(), store, nil, decls[0], "T1", "tester", "test"); err != nil {
		t.Fatal(err)
	}
	if missing, _ = gate.FeatureReady(context.Background(), "linear_sync"); len(missing) != 0 {
		t.Fatalf("feature should be ready, missing %v", missing)
	}
}
