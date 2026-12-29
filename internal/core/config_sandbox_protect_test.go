package core

import (
	"path/filepath"
	"slices"
	"testing"
)

// The keystore and the database hold every credential and every conversation. They live in the
// instance dir, and the keystore may also sit in the config dir when the two differ (a
// --profile run), so a confined child is denied all of them (KOP-313). The WAL and the shared
// memory file hold recent rows that are not yet in the main database file.
func TestProtectedPathsCoverKeystoreAndDatabase(t *testing.T) {
	inst := filepath.Join(t.TempDir(), "inst")
	cfg := DefaultConfig()
	cfg.Database.Path = filepath.Join(inst, "state.db")

	got := cfg.ProtectedPaths()
	want := []string{
		filepath.Join(inst, "keystore.enc"), filepath.Join(inst, "machine-id"),
		filepath.Join(inst, "state.db"), filepath.Join(inst, "state.db-wal"), filepath.Join(inst, "state.db-shm"),
		filepath.Join(ConfigDir(), "keystore.enc"), filepath.Join(ConfigDir(), "machine-id"),
	}
	for _, p := range want {
		if !slices.Contains(got, p) {
			t.Errorf("ProtectedPaths() = %v, missing %s", got, p)
		}
	}
	sorted := slices.Clone(got)
	slices.Sort(sorted)
	if len(slices.Compact(sorted)) != len(got) {
		t.Errorf("ProtectedPaths() has duplicates: %v", got)
	}
}

// sandbox.env_passthrough is empty by default: no secret leaves unless the operator lists it.
func TestEnvPassthroughDefaultsEmpty(t *testing.T) {
	if got := DefaultConfig().Sandbox.EnvPassthrough; len(got) != 0 {
		t.Fatalf("default sandbox.env_passthrough = %v, want empty", got)
	}
}
