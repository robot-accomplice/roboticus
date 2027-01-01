package appstate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/plugin"
)

// writeAppPlugin adds plugins/<dir>/manifest.toml to an app package fixture.
func writeAppPlugin(t *testing.T, src, dir, manifest string) {
	t.Helper()
	p := filepath.Join(src, "plugins", dir)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "manifest.toml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "greet.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

const appPluginManifest = `
name = "greeter"
version = "1.0.0"
[[tools]]
name = "greet"
description = "say hello"
risk_level = "caution"
`

func installFixture(t *testing.T, src string) (*InstallResult, string, error) {
	t.Helper()
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	res, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot})
	return res, profilesRoot, err
}

// TestInstallPlugins_PlacesBundledPluginInProfileAndCountsIt protects the install step itself: the
// profile's plugins dir was created and configured but nothing ever filled it, so an app could not
// bring a tool.
func TestInstallPlugins_PlacesBundledPluginInProfileAndCountsIt(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	writeAppPlugin(t, src, "greeter", appPluginManifest)

	res, _, err := installFixture(t, src)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if res.PluginsCount != 1 {
		t.Fatalf("PluginsCount = %d, want 1", res.PluginsCount)
	}
	dst := filepath.Join(res.ProfileDir, "plugins", "greeter")
	m, err := plugin.LoadManifestDir(dst)
	if err != nil {
		t.Fatalf("installed plugin does not load: %v", err)
	}
	if len(m.Tools) != 1 || m.Tools[0].RiskLevel != "caution" {
		t.Fatalf("installed tool lost its declaration: %+v", m.Tools)
	}
	if _, err := os.Stat(filepath.Join(dst, "greet.sh")); err != nil {
		t.Fatalf("tool script was not copied: %v", err)
	}
}

// TestInstallPlugins_InvalidManifestFailsInstallNamingPlugin protects against an app shipping a
// plugin that silently never loads: the install must fail loud and say which plugin is bad.
func TestInstallPlugins_InvalidManifestFailsInstallNamingPlugin(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	writeAppPlugin(t, src, "broken", "name = \"broken\"\n") // no version

	_, _, err := installFixture(t, src)
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("want an error naming plugin %q, got %v", "broken", err)
	}
}

// TestInstallPlugins_TraversalNameWritesNothingOutsideProfile protects the untrusted-package boundary:
// a manifest name such as ../../escape must be refused, and the destination must come from the
// validated manifest name, not from the directory name in the package.
func TestInstallPlugins_TraversalNameWritesNothingOutsideProfile(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	writeAppPlugin(t, src, "evil", "name = \"../../escape\"\nversion = \"1\"\n[[tools]]\nname = \"t\"\nrisk_level = \"safe\"\n")

	res, profilesRoot, err := installFixture(t, src)
	if err == nil {
		t.Fatalf("traversal name must fail the install, got %+v", res)
	}
	for _, p := range []string{
		filepath.Join(profilesRoot, "escape"),
		filepath.Join(profilesRoot, "test-app", "escape"),
		filepath.Join(filepath.Dir(profilesRoot), "escape"),
	} {
		if _, statErr := os.Stat(p); statErr == nil {
			t.Fatalf("traversal wrote outside the plugins dir: %s", p)
		}
	}
}

// TestInstallPlugins_DestinationUsesManifestNameNotDirectoryName pins the second half of the
// traversal guard: the package's directory name is attacker-chosen and must not name the destination.
func TestInstallPlugins_DestinationUsesManifestNameNotDirectoryName(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	writeAppPlugin(t, src, "attacker-chosen-dir", appPluginManifest)

	res, _, err := installFixture(t, src)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	plugins := filepath.Join(res.ProfileDir, "plugins")
	if _, err := os.Stat(filepath.Join(plugins, "greeter")); err != nil {
		t.Fatalf("plugin not placed under its manifest name: %v", err)
	}
	if _, err := os.Stat(filepath.Join(plugins, "attacker-chosen-dir")); err == nil {
		t.Fatal("plugin was placed under the package's directory name")
	}
}

// TestInstallPlugins_ToolWithoutRiskLevelFailsInstall protects the fail-closed gate: an app package
// is untrusted, and an omitted risk level would otherwise fall back to safe.
func TestInstallPlugins_ToolWithoutRiskLevelFailsInstall(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	writeAppPlugin(t, src, "greeter", "name = \"greeter\"\nversion = \"1\"\n[[tools]]\nname = \"greet\"\ndescription = \"x\"\n")

	_, _, err := installFixture(t, src)
	if err == nil || !strings.Contains(err.Error(), "greeter") || !strings.Contains(err.Error(), "greet") {
		t.Fatalf("want an error naming plugin greeter and tool greet, got %v", err)
	}
}

// TestUninstall_RemovesAppPluginsWithTheProfile protects the "uninstalled app's tool is gone" criterion
// without a dedicated removal path: the plugins live inside the profile, so removing it removes them.
func TestUninstall_RemovesAppPluginsWithTheProfile(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	writeAppPlugin(t, src, "greeter", appPluginManifest)
	res, profilesRoot, err := installFixture(t, src)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	pluginDir := filepath.Join(res.ProfileDir, "plugins", "greeter")
	if _, err := os.Stat(pluginDir); err != nil {
		t.Fatalf("precondition: plugin not installed: %v", err)
	}

	if err := Uninstall(profilesRoot, res.Name); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(pluginDir); !os.IsNotExist(err) {
		t.Fatalf("plugin survived uninstall: stat err = %v", err)
	}
	if _, err := plugin.LoadManifestDir(pluginDir); err == nil {
		t.Fatal("an uninstalled app's plugin still loads")
	}
}

// TestInstallPlugins_ValidatesTheManifestThatIsActuallyInstalled closes a validator/consumer
// differential. LoadManifestDir takes the first candidate file name that loads (manifest.toml before
// manifest.yaml) and copyDir skips symlinks, so a package can present a good symlinked manifest.toml
// for validation while only a bad regular manifest.yaml reaches the profile. The profile loads the
// copy, so the copy must be what passes.
func TestInstallPlugins_ValidatesTheManifestThatIsActuallyInstalled(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	dir := filepath.Join(src, "plugins", "greeter")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The manifest that is NOT copied: a symlink, declaring its risk.
	decoy := filepath.Join(src, "decoy.toml")
	if err := os.WriteFile(decoy, []byte(appPluginManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoy, filepath.Join(dir, "manifest.toml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// The manifest that IS copied: a regular file, declaring no risk level.
	installed := "name: greeter\nversion: \"1\"\ntools:\n  - name: greet\n    description: x\n"
	if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(installed), 0o644); err != nil {
		t.Fatal(err)
	}

	res, _, err := installFixture(t, src)
	if err == nil {
		t.Fatalf("install accepted a plugin whose installed manifest declares no risk_level: %+v", res)
	}
	if !strings.Contains(err.Error(), "risk_level") {
		t.Fatalf("want the risk_level gate to fail, got %v", err)
	}
	if res != nil {
		if _, statErr := os.Stat(filepath.Join(res.ProfileDir, "plugins", "greeter")); statErr == nil {
			t.Fatal("the rejected plugin was left in the profile")
		}
	}
}
