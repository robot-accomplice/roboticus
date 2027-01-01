package core

import (
	"os"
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

// sandbox.confine_bash is ON unless the operator turns it off. The soak's source config sets
// sandbox.enabled = false, so if bash confinement followed that key the 2026-09-30 incident
// (a model-written rm deleting the instance home) would stay possible on the very host that
// found it. A config written before the key existed must therefore load as confined.
func TestConfineBashDefaultsOn(t *testing.T) {
	if !DefaultConfig().Sandbox.ConfineBash {
		t.Fatal("DefaultConfig must confine bash")
	}
	load := func(body string) Config {
		t.Helper()
		path := filepath.Join(t.TempDir(), "roboticus.toml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfigFromFile(path)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		return cfg
	}
	if !load("[sandbox]\nenabled = false\n").Sandbox.ConfineBash {
		t.Error("a config that predates confine_bash (and disables the child sandbox) must still confine bash")
	}
	if load("[sandbox]\nconfine_bash = false\n").Sandbox.ConfineBash {
		t.Error("an explicit confine_bash = false must be honoured")
	}
}

// security.untrusted_taint is ON unless the agent turns it off (KOP-311). A config written before
// the key existed must load with the gate on.
func TestUntrustedTaintDefaultsOn(t *testing.T) {
	if !DefaultConfig().Security.UntrustedTaint {
		t.Fatal("DefaultConfig must turn the taint gate on")
	}
	load := func(body string) Config {
		t.Helper()
		path := filepath.Join(t.TempDir(), "roboticus.toml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfigFromFile(path)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		return cfg
	}
	if !load("[security]\nallowed_paths = []\n").Security.UntrustedTaint {
		t.Error("a config that predates untrusted_taint must load with the gate on")
	}
	if load("[security]\nuntrusted_taint = false\n").Security.UntrustedTaint {
		t.Error("an explicit untrusted_taint = false must be honoured")
	}
}

// Regression for KOP-212: security.filesystem.tool_allowed_paths and
// security.filesystem.script_allowed_paths must not be silently inert aliases;
// NormalizePaths folds them into canonical security.allowed_paths / script_allowed_paths,
// and CheckPathAccess fails closed on missing caller context.
func TestKOP212_AllowedPathAliasesFoldAndCheckPathAccessFailsClosed(t *testing.T) {
	ws := t.TempDir()
	extra := t.TempDir()
	scriptDir := t.TempDir()

	cfg := DefaultConfig()
	cfg.Agent.Workspace = ws
	cfg.Security.AllowedPaths = nil
	cfg.Security.ScriptAllowedPaths = nil
	cfg.Security.Filesystem.ToolAllowedPaths = []string{extra}
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{scriptDir}
	cfg.NormalizePaths()

	target := filepath.Join(extra, "cv.pdf")
	if dec := CheckPathAccess(PathAccessRequest{
		Surface:       "tool",
		Target:        target,
		WorkspaceRoot: ws,
		AllowedPaths:  cfg.Security.AllowedPaths,
	}); !dec.Allowed {
		t.Fatalf("folded tool_allowed_paths entry must grant access via canonical allowed_paths; got %+v", dec)
	}

	scriptTarget := filepath.Join(scriptDir, "run.py")
	if dec := CheckPathAccess(PathAccessRequest{
		Surface:       "script",
		Target:        scriptTarget,
		WorkspaceRoot: ws,
		AllowedPaths:  cfg.Security.AllowedPaths,
	}); !dec.Allowed {
		t.Fatalf("folded script_allowed_paths entry must grant access; got %+v", dec)
	}

	// Fail closed whenever the caller omits required context.
	missingContext := []struct {
		name string
		req  PathAccessRequest
	}{
		{"missing surface", PathAccessRequest{Target: target, WorkspaceRoot: ws, AllowedPaths: cfg.Security.AllowedPaths}},
		{"missing target", PathAccessRequest{Surface: "tool", WorkspaceRoot: ws, AllowedPaths: cfg.Security.AllowedPaths}},
		{"missing workspace", PathAccessRequest{Surface: "tool", Target: target, AllowedPaths: cfg.Security.AllowedPaths}},
	}
	for _, tc := range missingContext {
		if dec := CheckPathAccess(tc.req); dec.Allowed {
			t.Errorf("%s: CheckPathAccess must fail closed, got %+v", tc.name, dec)
		}
	}
}
