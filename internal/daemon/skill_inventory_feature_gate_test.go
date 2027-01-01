package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/agent/skills"
	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

const gatedSkillFeature = "linear_sync"

func writeGatedSkillFile(t *testing.T, path, name, keyword, feature string) {
	t.Helper()
	body := "---\nname: " + name + "\nrequires_feature: " + feature +
		"\ntriggers:\n  keywords: [\"" + keyword + "\"]\n---\nSkill body."
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write skill file: %v", err)
	}
}

// A skill that declares requires_feature must stay out of the matcher while a
// required setting of that feature is unset, and load once the setting is set.
func TestSkillInventoryReload_GatedSkillBlockedUntilFeatureReady(t *testing.T) {
	store := testutil.TempStore(t)
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Agent.Workspace = filepath.Join(t.TempDir(), "workspace")
	cfg.Skills.Directory = dir
	writeGatedSkillFile(t, filepath.Join(dir, "gated.md"), "gated-skill", "gatedword", gatedSkillFeature)

	decls := []configstate.AppSettingDecl{{
		Key: "linear.team_id", Type: configstate.SettingTypeString,
		Description: "Linear team", Feature: gatedSkillFeature,
	}}
	matcher := skills.NewMatcher(nil)
	inventory := newSkillInventory(&cfg, store, skills.NewLoader(), matcher)
	inventory.SetFeatureGate(configstate.NewFeatureGate(store, decls))

	if _, err := inventory.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := matcher.Match("use gatedword"); got != nil {
		t.Fatalf("gated skill loaded while setting unset: %s", got.Name())
	}
	for _, n := range inventory.Names() {
		if n == "gated-skill" {
			t.Fatal("gated skill leaked into runtime names while blocked")
		}
	}
	if m := inventory.BlockedFeatures()["gated-skill"]; len(m) != 1 || m[0] != "linear.team_id" {
		t.Fatalf("blocked report must name the missing key, got %v", m)
	}

	if err := configstate.SetAppSetting(context.Background(), store, nil, decls[0], "TEAM-1", "tester", "test"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := inventory.Reload(context.Background()); err != nil {
		t.Fatalf("reload after set: %v", err)
	}
	if got := matcher.Match("use gatedword"); got == nil || got.Name() != "gated-skill" {
		t.Fatalf("gated skill must load once the setting is set: %#v", got)
	}
}

// A skill whose requires_feature no manifest declares (a typo, or the app is not installed) must
// not load: unknown features fail closed.
func TestSkillInventoryReload_UndeclaredFeatureSkillDoesNotLoad(t *testing.T) {
	store := testutil.TempStore(t)
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Agent.Workspace = filepath.Join(t.TempDir(), "workspace")
	cfg.Skills.Directory = dir
	writeGatedSkillFile(t, filepath.Join(dir, "typo.md"), "typo-skill", "typoword", "linear_snyc")

	matcher := skills.NewMatcher(nil)
	inventory := newSkillInventory(&cfg, store, skills.NewLoader(), matcher)
	inventory.SetFeatureGate(configstate.NewFeatureGate(store, []configstate.AppSettingDecl{{
		Key: "linear.team_id", Type: configstate.SettingTypeString, Description: "d", Feature: gatedSkillFeature,
	}}))
	if _, err := inventory.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := matcher.Match("use typoword"); got != nil {
		t.Fatalf("skill with an undeclared feature loaded: %s", got.Name())
	}
}
