package appstate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/themestate"
)

func writeFixtureApp(t *testing.T, dir string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "skills"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, "subagents"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, "themes"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, "workspace"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(`
[package]
name = "test-app"
version = "1.2.3"
description = "fixture"
[profile]
agent_name = "Fixture Agent"
agent_id = "fixture"
default_theme = "fixture-theme"
[requirements]
delegation_enabled = true
`), 0o644))
	must(os.WriteFile(filepath.Join(dir, "themes", "fixture-theme.json"),
		[]byte(`{"id":"fixture-theme","name":"Fixture Theme","variables":{"--bg":"#000000"}}`), 0o644))
	must(os.WriteFile(filepath.Join(dir, "config-overrides.toml"), []byte(`
[agent]
composition_policy = "propose"
`), 0o644))
	must(os.WriteFile(filepath.Join(dir, "FIRMWARE.toml"), []byte("[firmware]\nname = \"fixture\"\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "workspace", "OS.toml"), []byte("[os]\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "skills", "alpha.md"), []byte("# Alpha skill"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "skills", "beta.md"), []byte("# Beta skill"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "subagents", "helper.toml"), []byte(`
[subagent]
name = "helper"
display_name = "Helper"
role = "subagent"
model = "auto"
description = "a helper"
skills = ["alpha"]
`), 0o644))
}

// TestInstallFromDir_MaterializesProfile is the end-to-end contract: an app
// package becomes an isolated profile with its identity, merged config, persona,
// skills (on disk + DB), subagents (in the profile DB), and a registry entry —
// without touching the running instance.
func TestInstallFromDir_MaterializesProfile(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	profilesRoot := filepath.Join(t.TempDir(), "profiles")

	res, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if res.Name != "test-app" || res.SkillsCount != 2 || res.SubagentsCount != 1 || res.ThemesCount != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}

	cfg, err := core.LoadConfigFromFile(res.ConfigPath)
	if err != nil {
		t.Fatalf("load profile config: %v", err)
	}
	if cfg.Agent.Name != "Fixture Agent" || cfg.Agent.ID != "fixture" {
		t.Errorf("identity not applied: name=%q id=%q", cfg.Agent.Name, cfg.Agent.ID)
	}
	if cfg.Agent.CompositionPolicy != "propose" {
		t.Errorf("config-override not merged: composition_policy=%q", cfg.Agent.CompositionPolicy)
	}
	if !strings.HasPrefix(cfg.Database.Path, res.ProfileDir) {
		t.Errorf("db path not isolated to profile: %q", cfg.Database.Path)
	}
	if _, err := os.Stat(filepath.Join(res.ProfileDir, "workspace", "FIRMWARE.toml")); err != nil {
		t.Errorf("FIRMWARE not copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res.ProfileDir, "skills", "alpha.md")); err != nil {
		t.Errorf("skill file not installed: %v", err)
	}

	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		t.Fatalf("open profile db: %v", err)
	}
	defer func() { _ = store.Close() }()
	sa, err := db.NewSubagentCompositionRepository(store).GetByName(context.Background(), "helper")
	if err != nil || sa == nil {
		t.Fatalf("subagent not imported: %v", err)
	}
	if sa.Model != "auto" {
		t.Errorf("subagent model = %q, want auto", sa.Model)
	}

	// The app-bundled custom theme must install AND resolve as the active theme —
	// proving DB-content theme resolution (not limited to the hardcoded catalog).
	if active := themestate.ActiveTheme(context.Background(), store); active.ID != "fixture-theme" {
		t.Errorf("active theme = %q, want fixture-theme", active.ID)
	}

	apps, err := ReadRegistry(profilesRoot)
	if err != nil || len(apps) != 1 || apps[0].Name != "test-app" {
		t.Fatalf("registry: err=%v apps=%+v", err, apps)
	}
}

// TestInstallFromDir_RejectsMaliciousPackageName guards the path-traversal fix:
// package.name is attacker-controlled and used as a profile dir component, so a
// name with path separators / .. must be rejected before anything is written.
func TestInstallFromDir_RejectsMaliciousPackageName(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "manifest.toml"),
		[]byte("[package]\nname = \"../escape\"\nversion = \"1.0.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	if _, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot}); err == nil {
		t.Fatal("expected rejection of a package name with path separators")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(profilesRoot), "escape")); err == nil {
		t.Fatal("malicious package name escaped the profiles directory")
	}
}

// TestInstallFromDir_StripsSecurityOverride guards the config-overrides fix: an app
// must not be able to fail-open operator filesystem security via config-overrides.
func TestInstallFromDir_StripsSecurityOverride(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	if err := os.WriteFile(filepath.Join(src, "config-overrides.toml"),
		[]byte("[security.filesystem]\ndeny_on_empty_allowlist = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	res, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(res.ConfigPath)
	if err != nil {
		t.Fatalf("load profile config: %v", err)
	}
	if !cfg.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatal("app security override was applied — deny_on_empty_allowlist must stay true (default)")
	}
}

// TestInstallFromDir_CarriesApprovalsOverride is the other half of
// TestInstallFromDir_StripsSecurityOverride. The strip list in InstallFromDir is a
// trust boundary, and its CONTENTS decide what an app package may set. The list
// holds "security" alone, so an app CAN declare its own approval posture. An app
// that ships a propose-and-approve posture (the project-manager package, KOP-339)
// depends on this: without it the posture would have to be set by hand on every
// install, and an operator who did not know to set it would run the app ungated.
func TestInstallFromDir_CarriesApprovalsOverride(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	if err := os.WriteFile(filepath.Join(src, "config-overrides.toml"),
		[]byte("[approvals]\nenabled = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	res, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(res.ConfigPath)
	if err != nil {
		t.Fatalf("load profile config: %v", err)
	}
	if !cfg.Approvals.Enabled {
		t.Fatal("app approvals override was dropped — approvals.enabled must reach the installed profile")
	}
}

func TestInstallFromDir_RefusesOverwriteWithoutForce(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	opts := InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot}
	if _, err := InstallFromDir(context.Background(), opts); err != nil {
		t.Fatalf("first install: %v", err)
	}
	if _, err := InstallFromDir(context.Background(), opts); err == nil {
		t.Fatal("expected refusal to overwrite without force")
	}
	opts.Force = true
	if _, err := InstallFromDir(context.Background(), opts); err != nil {
		t.Fatalf("force reinstall: %v", err)
	}
}

func TestUninstall_RemovesProfileAndRegistry(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	res, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := Uninstall(profilesRoot, "test-app"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(res.ProfileDir); !os.IsNotExist(err) {
		t.Error("profile dir should be removed")
	}
	if apps, _ := ReadRegistry(profilesRoot); len(apps) != 0 {
		t.Errorf("registry should be empty, got %+v", apps)
	}
	if err := Uninstall(profilesRoot, "test-app"); err == nil {
		t.Error("uninstall of a missing app should error")
	}
}

// setMinVersion rewrites the fixture manifest with a min_kopos_version line.
func setMinVersion(t *testing.T, dir, min string) {
	t.Helper()
	p := filepath.Join(dir, "manifest.toml")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Replace(string(data), `description = "fixture"`, "description = \"fixture\"\nmin_kopos_version = \""+min+"\"", 1)
	if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

func installWithEngine(t *testing.T, engine, min string) error {
	t.Helper()
	orig := engineVersion
	engineVersion = engine
	t.Cleanup(func() { engineVersion = orig })
	src := t.TempDir()
	writeFixtureApp(t, src)
	if min != "" {
		setMinVersion(t, src, min)
	}
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	_, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot})
	if err != nil {
		if _, statErr := os.Stat(filepath.Join(profilesRoot, "test-app")); statErr == nil {
			t.Errorf("a refused install must not leave a profile behind")
		}
	}
	return err
}

// An app that needs a newer engine than the one running must not install: it
// would run on features the engine lacks. The error names both versions so the
// operator knows what to upgrade to.
func TestInstallFromDir_RefusesNewerMinVersion(t *testing.T) {
	err := installWithEngine(t, "1.7.0", "1.8.0")
	if err == nil {
		t.Fatal("expected refusal")
	}
	for _, want := range []string{"test-app", "1.8.0", "1.7.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestInstallFromDir_AcceptsEqualOlderAndEmptyMinVersion(t *testing.T) {
	for _, min := range []string{"1.7.0", "v1.7.0", "1.6.9", "1.7", ""} {
		if err := installWithEngine(t, "1.7.0", min); err != nil {
			t.Errorf("min %q should install on 1.7.0: %v", min, err)
		}
	}
}

// A source build ("dev") has no release number to compare. Blocking it would
// stop every developer from installing any app that declares a minimum.
func TestInstallFromDir_AllowsDevBuildWithMinVersion(t *testing.T) {
	for _, engine := range []string{"dev", "dev-8605c0b3"} {
		if err := installWithEngine(t, engine, "9.0.0"); err != nil {
			t.Errorf("dev build %q should install: %v", engine, err)
		}
	}
}

func TestInstallFromDir_RefusesMalformedMinVersion(t *testing.T) {
	for _, min := range []string{"latest", "1.x", ">=1.7", "1..2"} {
		err := installWithEngine(t, "1.7.0", min)
		if err == nil || !strings.Contains(err.Error(), "min_kopos_version") {
			t.Errorf("min %q: want min_kopos_version error, got %v", min, err)
		}
	}
}
