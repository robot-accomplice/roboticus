package core

import (
	"path/filepath"
	"testing"
)

// TestSandboxConfigMapping pins the config -> security.SandboxConfig mapping.
// The mapping is load-bearing for confinement correctness: the writable
// workspace MUST be the roboticus data dir, otherwise a confined child cannot
// reach state.db, the agent workspace, or provisioned artifacts and the daemon
// breaks under Landlock. allowed_paths and the limits must carry through
// verbatim or the operator's policy is silently dropped.
func TestSandboxConfigMapping(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "inst")
	cfg := DefaultConfig()
	cfg.Database.Path = filepath.Join(dataDir, "state.db") // makes InstanceDir deterministic
	cfg.Sandbox = SandboxCfg{
		Enabled:        true,
		MaxMemoryBytes: 512 << 20,
		AllowedPaths:   []string{"/opt/data", "/srv/cache"},
	}

	got := cfg.SandboxConfig()

	if !got.Enabled {
		t.Error("Enabled should map through as true")
	}
	if got.MaxMemoryBytes != 512<<20 {
		t.Errorf("MaxMemoryBytes = %d, want %d", got.MaxMemoryBytes, 512<<20)
	}
	if want := InstanceDir(&cfg); got.WorkspaceDir != want {
		t.Errorf("WorkspaceDir = %q, want data dir %q", got.WorkspaceDir, want)
	}
	if len(got.AllowedPaths) != 2 || got.AllowedPaths[0] != "/opt/data" || got.AllowedPaths[1] != "/srv/cache" {
		t.Errorf("AllowedPaths = %v, want operator allow-list carried verbatim", got.AllowedPaths)
	}
}

// TestSandboxApplierGatedOnEnabled verifies the applier is installed only when
// sandboxing is enabled. A non-nil hook when disabled would silently wrap every
// supervised child even though the operator turned confinement off; a nil hook
// when enabled would leave children unconfined despite the operator turning it
// on. Both are confinement-correctness regressions, so the gate is tested
// directly rather than via behavior that can't fail when the gate changes.
func TestSandboxApplierGatedOnEnabled(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Sandbox.Enabled = false
	if cfg.SandboxApplier() != nil {
		t.Error("SandboxApplier() must be nil when sandboxing is disabled (no proc hook installed)")
	}

	cfg.Sandbox.Enabled = true
	if cfg.SandboxApplier() == nil {
		t.Error("SandboxApplier() must be non-nil when sandboxing is enabled")
	}
}
