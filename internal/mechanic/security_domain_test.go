package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// writeTempSecurityConfig writes raw TOML to a throwaway config file under
// t.TempDir and returns its path, so the security domain only ever reads/writes a
// disposable file — never ~/.roboticus or ~/.roboticus-dev.
func writeTempSecurityConfig(t *testing.T, toml string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

// TestSecurityDomain_ManualAnomalyNeverApplied seeds an overbroad protected path
// ("/"), which is a MANUAL finding (narrowing is the operator's call). It must be
// proposed in propose mode AND stay in Proposed under confirmed apply — a manual
// finding is never auto-applied even when the operator confirms the pass.
func TestSecurityDomain_ManualAnomalyNeverApplied(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := filepath.Join(home, "roboticus.toml")
	if err := os.WriteFile(path, []byte("[security]\nprotected_paths = [\"/\"]\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := &core.Config{}
	cfg.Security.ProtectedPaths = []string{"/"}
	cfg.Database.Path = filepath.Join(home, "state.db")

	d := securityDomain{cfg: cfg, path: path}

	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(prop.Applied) != 0 {
		t.Fatalf("propose mode must apply nothing, got %+v", prop.Applied)
	}
	if !actionMentions(prop.Proposed, "/") {
		t.Fatalf("expected the overbroad protected path in proposal, got %+v", prop.Proposed)
	}

	// Confirmed apply: the MANUAL overbroad path is still NOT applied.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply Repair: %v", err)
	}
	if len(appl.Applied) != 0 {
		t.Fatalf("manual overbroad-path finding MUST NOT be auto-applied; got %+v", appl.Applied)
	}
	if !actionMentions(appl.Proposed, "/") {
		t.Fatalf("manual finding must stay in Proposed under confirmed apply; got %+v", appl.Proposed)
	}
	// SAFETY: the overbroad path must remain on disk verbatim (never auto-narrowed).
	after, _ := os.ReadFile(path)
	if string(after) != "[security]\nprotected_paths = [\"/\"]\n" {
		t.Fatalf("confirmed apply must not touch the manual overbroad path; file now:\n%s", after)
	}
}

// TestSecurityDomain_RepairableAppliedOnConfirm seeds a blank protected_paths
// entry + a fail-open sandbox (both safe REPAIRABLE) and proves: propose mode
// surfaces them as repairable with no write; confirmed apply removes the blank
// entry and fails the sandbox closed (backup written; config still valid).
func TestSecurityDomain_RepairableAppliedOnConfirm(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := filepath.Join(home, "roboticus.toml")
	original := "[security]\nprotected_paths = [\"/etc/secrets\", \"\"]\n\n[security.filesystem]\ndeny_on_empty_allowlist = false\n\n[sandbox]\nenabled = true\nallowed_paths = []\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := &core.Config{}
	cfg.Security.ProtectedPaths = []string{"/etc/secrets", ""}
	cfg.Sandbox.Enabled = true
	cfg.Database.Path = filepath.Join(home, "state.db")

	d := securityDomain{cfg: cfg, path: path}

	// Propose: repairable findings surfaced, file untouched.
	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(prop.Applied) != 0 {
		t.Fatalf("propose mode must apply nothing, got %+v", prop.Applied)
	}
	if !actionMentions(prop.Proposed, "deny_on_empty_allowlist") {
		t.Fatalf("expected fail-closed sandbox proposal, got %+v", prop.Proposed)
	}
	if after, _ := os.ReadFile(path); string(after) != original {
		t.Fatalf("propose mode mutated the config file")
	}

	// Confirmed apply: repairable findings are written.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply Repair: %v", err)
	}
	if len(appl.Applied) != 2 {
		t.Fatalf("expected 2 applied repairs on confirm; got %+v", appl.Applied)
	}

	reloaded, err := core.LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload repaired config: %v", err)
	}
	if got := reloaded.Security.ProtectedPaths; len(got) != 1 || got[0] != "/etc/secrets" {
		t.Fatalf("blank entry not normalized on disk: %+v", got)
	}
	if !reloaded.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatalf("sandbox was not failed closed on disk (posture must tighten)")
	}
}

// TestSecurityDomain_HealthyProposesNothing proves a sane posture (resolvable
// protected path, openable keystore home, no fail-open sandbox) proposes nothing.
func TestSecurityDomain_HealthyProposesNothing(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := writeTempSecurityConfig(t, "[security]\nprotected_paths = [\""+filepath.ToSlash(filepath.Join(home, "secrets"))+"\"]\n")

	cfg := &core.Config{}
	cfg.Security.ProtectedPaths = []string{filepath.Join(home, "secrets")}
	cfg.Database.Path = filepath.Join(home, "state.db")

	d := securityDomain{cfg: cfg, path: path}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if len(rep.Proposed) != 0 {
		t.Fatalf("healthy posture must propose nothing, got %+v", rep.Proposed)
	}
}
