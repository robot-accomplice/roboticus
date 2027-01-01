package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// initConfig is the only point in the process that knows BOTH the instance root and the
// profile name: it reads core.ConfigDir() before it records the profile's own config as
// the loaded file. It must record the instance root there, or every later caller of
// core.ProfilesRoot resolves the profiles tree inside the selected profile (KOP-335).
func TestInitConfig_ProfileRecordsTheInstanceRoot(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	isolateInitConfig(t)

	instance := filepath.Join(home, ".roboticus")
	profileDir := filepath.Join(instance, "profiles", "pm")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatalf("make profile dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(profileDir, "roboticus.toml"), []byte("[server]\nport = 4455\n"), 0o600); err != nil {
		t.Fatalf("write profile config: %v", err)
	}

	cfgFile = ""
	t.Setenv("ROBOTICUS_CONFIG", "")
	t.Setenv("ROBOTICUS_PROFILE", "pm")

	initConfig()

	want := filepath.Join(instance, "profiles")
	if got := core.ProfilesRoot(); got != want {
		t.Errorf("core.ProfilesRoot() = %q, want %q: a --profile run must still resolve the instance profiles tree", got, want)
	}
	// ConfigDir itself must stay the profile's own directory: that is what makes the
	// profile's keystore, plugins and skills its own rather than the instance's.
	if got, want := core.ConfigDir(), profileDir; got != want {
		t.Errorf("core.ConfigDir() = %q, want %q", got, want)
	}
}
