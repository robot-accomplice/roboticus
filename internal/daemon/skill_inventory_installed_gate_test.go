package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/agent/skills"
	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// KOP-332. A gated skill INSTALLED FROM AN APP PACKAGE must be blocked exactly like one written to
// the skills directory by hand.
//
// The installer used to write its own frontmatter block and leave the package's block in the body,
// so the file carried two. The loader reads the first block only, never saw requires_feature, and
// the gate had nothing to act on: the skill loaded and ran with its required settings unset. The
// gate itself was never at fault, so a test that writes the file directly -- as every other gate
// test does -- cannot catch this. The install path is the thing under test.
func TestSkillInventoryReload_SkillInstalledFromAPackageStaysGated(t *testing.T) {
	store := testutil.TempStore(t)
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Agent.Workspace = filepath.Join(t.TempDir(), "workspace")
	cfg.Skills.Directory = dir

	const packaged = "---\n" +
		"name: planning\n" +
		"description: Plan work before acting.\n" +
		"requires_feature: " + gatedSkillFeature + "\n" +
		"triggers:\n  keywords: [\"packagedword\"]\n" +
		"---\nPlan the work.\n"

	path, err := db.NewInstaller(store, dir).Install(context.Background(), "planning", packaged)
	if err != nil {
		t.Fatalf("install: %v", err)
	}

	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read installed skill: %v", err)
	}
	if blocks := strings.Count(string(written), "\n---\n"); blocks != 1 {
		t.Errorf("installed skill has %d frontmatter separators, want 1; the loader reads only the first block:\n%s",
			blocks, written)
	}
	if !strings.Contains(string(written), "requires_feature: "+gatedSkillFeature) {
		t.Errorf("installed skill lost requires_feature:\n%s", written)
	}

	decls := []configstate.AppSettingDecl{{
		Key: "planning.ceiling", Type: configstate.SettingTypeString,
		Description: "Complexity ceiling", Feature: gatedSkillFeature,
	}}
	matcher := skills.NewMatcher(nil)
	inventory := newSkillInventory(&cfg, store, skills.NewLoader(), matcher)
	inventory.SetFeatureGate(configstate.NewFeatureGate(store, decls))

	if _, err := inventory.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := matcher.Match("use packagedword"); got != nil {
		t.Fatalf("an installed gated skill loaded while its settings are unset: %s", got.Name())
	}
	if m := inventory.BlockedFeatures()["planning"]; len(m) != 1 || m[0] != "planning.ceiling" {
		t.Fatalf("blocked report must name the missing key, got %v", m)
	}

	// And it must load once the setting is set, so the test cannot pass by the skill being broken.
	if err := configstate.SetAppSetting(
		context.Background(), store, nil, decls[0], "7", "tester", "test"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := inventory.Reload(context.Background()); err != nil {
		t.Fatalf("reload after set: %v", err)
	}
	got := matcher.Match("use packagedword")
	if got == nil || got.Name() != "planning" {
		t.Fatalf("installed skill must load once the setting is set: %#v", got)
	}
	if got.Manifest.Description != "Plan work before acting." {
		t.Errorf("installed skill lost its description: %q", got.Manifest.Description)
	}
}
