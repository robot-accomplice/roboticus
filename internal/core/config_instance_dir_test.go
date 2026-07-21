package core

import (
	"path/filepath"
	"testing"
)

// TestConfigDir_FollowsTheLoadedInstance_NotProd pins H8: an eval/dev instance must never write
// its state into the operator's production directory.
//
// ConfigDir() was hardcoded to ~/.roboticus, and it is the parent of operative, instance-OWNED
// state: keystore.enc (SECRETS), machine-id, wallet.json, and the plugin/skill/profile/theme
// roots. So a `--config ~/.roboticus-dev` run -- the documented way to test without touching
// prod -- silently wrote its secrets and plugin state into PROD. ~/.roboticus is the production
// instance; an eval box mutating it is the failure this guards.
func TestConfigDir_FollowsTheLoadedInstance_NotProd(t *testing.T) {
	t.Cleanup(func() { SetConfigFilePathOverride("") })

	devDir := filepath.Join(t.TempDir(), ".roboticus-dev")
	SetConfigFilePathOverride(filepath.Join(devDir, "roboticus.toml"))

	if got := ConfigDir(); got != devDir {
		t.Fatalf("ConfigDir() must follow the loaded config's instance: got %q, want %q", got, devDir)
	}

	// Every instance-owned artifact is derived by joining onto ConfigDir(), so pinning it pins
	// them all. keystore.enc is the one that matters most: a dev run writing there overwrites the
	// operator's PRODUCTION secrets.
	for _, artifact := range []string{"keystore.enc", "machine-id", "wallet.json", "skills", "profiles"} {
		if got := filepath.Join(ConfigDir(), artifact); filepath.Dir(got) != devDir {
			t.Errorf("%s must live in the RUNNING instance, not prod: got %q", artifact, got)
		}
	}
}

// TestConfigDir_DefaultsToProdWhenNoOverride pins the unchanged single-instance behaviour: with
// no --config recorded, ConfigDir stays ~/.roboticus. The H8 fix must not relocate the ordinary
// operator's directory.
func TestConfigDir_DefaultsToProdWhenNoOverride(t *testing.T) {
	t.Cleanup(func() { SetConfigFilePathOverride("") })
	SetConfigFilePathOverride("")

	want := filepath.Join(homeDir(), ".roboticus")
	if got := ConfigDir(); got != want {
		t.Fatalf("with no override ConfigDir() must stay the default instance: got %q, want %q", got, want)
	}
}
