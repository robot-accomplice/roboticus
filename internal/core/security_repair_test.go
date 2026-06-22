package core

import (
	"os"
	"path/filepath"
	"testing"
)

// fixableSecurityTOML seeds a persisted config with TWO safe-repairable posture
// issues — a blank protected_paths entry (normalize) and a fail-open sandbox:
// enabled, empty allowlist, deny_on_empty_allowlist=false (tighten) — plus an
// overbroad "/" allowed path that is MANUAL (must NOT appear in the safe-repair
// set). The mechanic security domain surfaces the manual one separately; the
// core repairer here only proposes the safe normalize/tighten changes.
const fixableSecurityTOML = `
[security]
protected_paths = ["/etc/secrets", ""]

[security.filesystem]
deny_on_empty_allowlist = false
tool_allowed_paths = ["/"]

[sandbox]
enabled = true
allowed_paths = []
`

// TestProposedSecurityRepairs_DetectsSafeOnly proves the safe-repair detector
// surfaces ONLY the normalize (blank entry) and tighten (fail-closed sandbox)
// changes, never the overbroad "/" allowlist (which is a manual operator call),
// and never mutates the file.
func TestProposedSecurityRepairs_DetectsSafeOnly(t *testing.T) {
	path := writeTempConfig(t, fixableSecurityTOML)

	repairs, err := ProposedSecurityRepairs(path)
	if err != nil {
		t.Fatalf("ProposedSecurityRepairs: %v", err)
	}

	byField := map[string]SecurityRepair{}
	for _, r := range repairs {
		byField[r.Field] = r
	}

	blank, ok := byField["security.protected_paths"]
	if !ok {
		t.Fatalf("expected blank protected_paths repair; got %+v", repairs)
	}
	if blank.Kind != SecurityRepairNormalize {
		t.Fatalf("blank-entry repair must be a normalize, got %q", blank.Kind)
	}

	deny, ok := byField["security.filesystem.deny_on_empty_allowlist"]
	if !ok {
		t.Fatalf("expected fail-closed sandbox repair; got %+v", repairs)
	}
	if deny.Kind != SecurityRepairTighten {
		t.Fatalf("fail-closed repair must be a tighten, got %q", deny.Kind)
	}

	// SAFETY: the overbroad "/" allowlist must NEVER be a safe repair — narrowing
	// is the operator's manual decision.
	for _, r := range repairs {
		if r.Field == "security.filesystem.tool_allowed_paths" {
			t.Fatalf("overbroad allowlist must not be auto-repairable; got %+v", r)
		}
		if r.Kind != SecurityRepairNormalize && r.Kind != SecurityRepairTighten {
			t.Fatalf("repair %+v has a non-normalize/non-tighten kind (would loosen posture)", r)
		}
	}

	// Detection is pure: file unchanged.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("re-read config: %v", err)
	}
	if string(after) != fixableSecurityTOML {
		t.Fatalf("detector mutated the config file")
	}
}

// TestApplySecurityRepairs_ConfirmTightensAndNormalizes proves the confirmed
// apply path backs up the original, removes the blank entry, fails the sandbox
// closed, leaves the on-disk config passing Validate(), and leaves NO safe
// repairs remaining. SAFETY: it never broadens the "/" allowlist and never
// clears a deny.
func TestApplySecurityRepairs_ConfirmTightensAndNormalizes(t *testing.T) {
	path := writeTempConfig(t, fixableSecurityTOML)

	applied, backupPath, err := ApplySecurityRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplySecurityRepairs(confirmed): %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("expected 2 applied safe repairs; got %+v", applied)
	}
	if backupPath == "" {
		t.Fatalf("expected a backup path on confirmed apply")
	}

	backup, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backup) != fixableSecurityTOML {
		t.Fatalf("backup does not contain original config; got:\n%s", backup)
	}

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload repaired config: %v", err)
	}

	// Normalize: the blank protected_paths entry is gone, the real one remains.
	if got := cfg.Security.ProtectedPaths; len(got) != 1 || got[0] != "/etc/secrets" {
		t.Fatalf("blank entry not normalized (or real entry dropped): %+v", got)
	}
	// Tighten: the sandbox now fails closed.
	if !cfg.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatalf("sandbox was not failed closed on disk")
	}
	// SAFETY: the overbroad allowlist must be untouched (never auto-narrowed).
	if got := cfg.Security.Filesystem.ToolAllowedPaths; len(got) != 1 || got[0] != "/" {
		t.Fatalf("manual overbroad allowlist must be preserved verbatim, got %+v", got)
	}

	// No safe repairs left to do.
	repairs, err := ProposedSecurityRepairs(path)
	if err != nil {
		t.Fatalf("ProposedSecurityRepairs after apply: %v", err)
	}
	if len(repairs) != 0 {
		t.Fatalf("expected no remaining safe repairs after apply; got %+v", repairs)
	}
}

// TestApplySecurityRepairs_DeclineIsNoOp proves a declined apply leaves the TOML
// byte-for-byte unchanged and writes no backup.
func TestApplySecurityRepairs_DeclineIsNoOp(t *testing.T) {
	path := writeTempConfig(t, fixableSecurityTOML)
	before, _ := os.ReadFile(path)

	applied, backupPath, err := ApplySecurityRepairs(path, false)
	if err != nil {
		t.Fatalf("ApplySecurityRepairs(declined): %v", err)
	}
	if backupPath != "" {
		t.Fatalf("declined apply must not write a backup; got %q", backupPath)
	}
	if len(applied) != 2 {
		t.Fatalf("declined apply should report 2 would-be repairs; got %+v", applied)
	}

	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatalf("declined apply mutated the config file")
	}
	if entries, _ := os.ReadDir(filepath.Join(filepath.Dir(path), "backups")); len(entries) != 0 {
		t.Fatalf("declined apply created backup files: %v", entries)
	}
}

// TestApplySecurityRepairs_SafeWhenNothingFixable proves apply is a no-op (no
// backup, no rewrite) when there is nothing safe to repair, even confirmed —
// e.g. an overbroad allowlist alone is manual, not auto-fixable.
func TestApplySecurityRepairs_SafeWhenNothingFixable(t *testing.T) {
	path := writeTempConfig(t, "[security.filesystem]\ntool_allowed_paths = [\"/\"]\n")

	applied, backupPath, err := ApplySecurityRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplySecurityRepairs: %v", err)
	}
	if len(applied) != 0 || backupPath != "" {
		t.Fatalf("expected no-op when nothing is safe-fixable; applied=%+v backup=%q", applied, backupPath)
	}
}
