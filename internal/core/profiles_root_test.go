package core

import (
	"path/filepath"
	"testing"
)

// A --profile run loads <instance>/profiles/<name>/roboticus.toml, so after the load
// ConfigDir() is the PROFILE's own directory. ProfilesRoot must still answer with the
// INSTANCE's profiles tree. Before KOP-335 the profiles root was derived from
// ConfigDir(), so `apps install --profile pm` wrote a second profile tree at
// <instance>/profiles/pm/profiles/pm, and --force deleted inside the wrong tree.
func TestProfilesRoot_UnderAProfileLoadIsTheInstanceTree(t *testing.T) {
	t.Cleanup(func() {
		SetConfigFilePathOverride("")
		SetInstanceConfigDir("")
	})

	instance := filepath.Join(t.TempDir(), ".roboticus")
	SetInstanceConfigDir(instance)
	SetConfigFilePathOverride(filepath.Join(instance, "profiles", "pm", "roboticus.toml"))

	want := filepath.Join(instance, "profiles")
	if got := ProfilesRoot(); got != want {
		t.Errorf("ProfilesRoot() = %q, want %q: a profile install must land in the instance tree, not inside the selected profile", got, want)
	}
}

// --config / ROBOTICUS_CONFIG name an INSTANCE, and everything the instance owns moves with
// them. KOP-335 asked for the profiles root to be computed from "the real config home"
// instead of ConfigDir(). Taken literally that pins profiles to ~/.roboticus and reinstates
// the incident ConfigDir's doc comment records: a --config ~/.roboticus-dev run writing its
// state into the operator's production instance. This test is the non-regression pin for
// that, and the reason the ticket's wording was narrowed to --profile alone.
func TestProfilesRoot_FollowsAnExplicitConfigInstance(t *testing.T) {
	t.Cleanup(func() {
		SetConfigFilePathOverride("")
		SetInstanceConfigDir("")
	})

	devDir := filepath.Join(t.TempDir(), ".roboticus-dev")
	SetConfigFilePathOverride(filepath.Join(devDir, "roboticus.toml"))

	want := filepath.Join(devDir, "profiles")
	if got := ProfilesRoot(); got != want {
		t.Errorf("ProfilesRoot() = %q, want %q: an explicit --config instance must keep its own profiles tree", got, want)
	}
}
