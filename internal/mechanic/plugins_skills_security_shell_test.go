package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// TestShell_PluginsSkillsSecurity_ReportOnlyNeverMutate proves the runner's
// risk-tiered choke point: with Apply=false (the heartbeat path), neither the
// plugins-skills domain nor the security domain mutates anything — the dead
// plugin dir stays in place, the stale skill stays enabled, and both report
// their findings as Proposed.
func TestShell_PluginsSkillsSecurity_ReportOnlyNeverMutate(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	pluginsDir := t.TempDir()
	home := t.TempDir()

	writeDeadPlugin(t, pluginsDir, "deadplugin")
	// Past the 90-day skill-retirement floor (distinct from StaleProceduralDays).
	staleUsed := time.Now().UTC().AddDate(0, 0, -(staleSkillRetirementDays + 5)).Format(skillTimeLayout)
	insertSkill(t, store, "s-stale", "stale-skill", 1, staleUsed)

	cfg := &core.Config{}
	cfg.Plugins.Dir = pluginsDir
	cfg.Learning.StaleProceduralDays = 30 // >0 keeps staleness detection enabled
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{"/"}

	rep, err := RunMechanic(ctx, Deps{Store: store, Config: cfg}, Options{
		Domains: []string{DomainPluginsSkills, DomainSecurity},
		Apply:   false,
	})
	if err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}
	if errs := rep.Errors(); len(errs) > 0 {
		t.Fatalf("RunMechanic reported errors: %v", errs)
	}

	// Nothing applied across either domain.
	if applied := rep.AutoApplied(); len(applied) != 0 {
		t.Fatalf("Apply=false must mutate nothing, got %d applied: %+v", len(applied), applied)
	}
	// Stale skill remains enabled (no DB mutation).
	if got := skillEnabledFlag(t, store, "stale-skill"); got != 1 {
		t.Fatalf("report-only run must not retire skill; enabled=%d, want 1", got)
	}
	// Both domains surfaced proposals.
	proposed := rep.Proposed()
	if !actionMentions(proposed, "stale-skill") {
		t.Fatalf("expected stale-skill proposal, got %+v", proposed)
	}
	if !actionMentions(proposed, "deadplugin") {
		t.Fatalf("expected deadplugin proposal, got %+v", proposed)
	}
	if !actionMentions(proposed, "overbroad") {
		t.Fatalf("expected security overbroad-path proposal, got %+v", proposed)
	}
}

// TestShell_Security_ApplyConfirmedRepairsButKeepsManual proves the new
// repair-on-approval contract through the full shell apply path: Apply=true+
// Confirmed (the only way a propose-only domain writes) APPLIES the safe
// repairable findings (the blank script_allowed_paths entry is removed and the
// fail-open sandbox is failed closed, with a backup written), while MANUAL
// findings (the overbroad "/" allowlist) are NEVER applied and stay in Proposed.
func TestShell_Security_ApplyConfirmedRepairsButKeepsManual(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := filepath.Join(home, "roboticus.toml")
	// sandbox + rate limiting already enabled so the only safe repairs are the
	// blank-entry normalize + fail-open-sandbox tighten this test targets.
	original := "[security.filesystem]\nscript_allowed_paths = [\"/etc/secrets\", \"\"]\ndeny_on_empty_allowlist = false\ntool_allowed_paths = [\"/\"]\n\n[sandbox]\nenabled = true\nallowed_paths = []\n\n[rate_limit]\nenabled = true\nrequests_per_window = 100\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{"/etc/secrets", ""}
	cfg.Security.Filesystem.ToolAllowedPaths = []string{"/"}
	cfg.Sandbox.Enabled = true
	cfg.RateLimit.Enabled = true

	rep, err := RunMechanic(ctx, Deps{Config: cfg, ConfigPath: path}, Options{
		Domains:   []string{DomainSecurity},
		Apply:     true,
		Confirmed: true,
	})
	if err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}
	if errs := rep.Errors(); len(errs) > 0 {
		t.Fatalf("RunMechanic reported errors: %v", errs)
	}

	// The safe repairs were applied (2: blank-entry normalize + sandbox tighten).
	applied := rep.AutoApplied()
	if len(applied) != 2 {
		t.Fatalf("confirmed apply must apply the 2 safe repairs; got %+v", applied)
	}
	// The MANUAL overbroad allowlist must remain in Proposed (never auto-applied).
	if !actionMentions(rep.Proposed(), "overbroad") {
		t.Fatalf("manual overbroad finding must stay in Proposed under confirmed apply; got %+v", rep.Proposed())
	}

	// On disk: blank entry normalized, sandbox failed closed, overbroad allowlist
	// preserved verbatim (posture only tightened/normalized, never loosened).
	reloaded, err := core.LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload repaired config: %v", err)
	}
	if got := reloaded.Security.Filesystem.ScriptAllowedPaths; len(got) != 1 || got[0] != "/etc/secrets" {
		t.Fatalf("blank entry not normalized on disk: %+v", got)
	}
	if !reloaded.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatalf("sandbox was not failed closed on disk")
	}
	if got := reloaded.Security.Filesystem.ToolAllowedPaths; len(got) != 1 || got[0] != "/" {
		t.Fatalf("manual overbroad allowlist must be preserved verbatim, got %+v", got)
	}
}

// TestShell_Security_HeartbeatApplyFalseNeverMutates proves the heartbeat path
// (Apply=false) writes NOTHING even when safe-repairable findings exist: the
// config is byte-unchanged and the findings surface as Proposed only.
func TestShell_Security_HeartbeatApplyFalseNeverMutates(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := filepath.Join(home, "roboticus.toml")
	original := "[security.filesystem]\nscript_allowed_paths = [\"/etc/secrets\", \"\"]\ndeny_on_empty_allowlist = false\n\n[sandbox]\nenabled = true\nallowed_paths = []\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{"/etc/secrets", ""}
	cfg.Sandbox.Enabled = true

	rep, err := RunMechanic(ctx, Deps{Config: cfg, ConfigPath: path}, Options{
		Domains: []string{DomainSecurity},
		Apply:   false,
	})
	if err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}
	if applied := rep.AutoApplied(); len(applied) != 0 {
		t.Fatalf("heartbeat (Apply=false) must mutate nothing, got %+v", applied)
	}
	if len(rep.Proposed()) == 0 {
		t.Fatalf("heartbeat must still surface findings as Proposed")
	}
	if after, _ := os.ReadFile(path); string(after) != original {
		t.Fatalf("heartbeat must leave the config byte-unchanged; file now:\n%s", after)
	}
	// No backups/ dir created.
	if entries, _ := os.ReadDir(filepath.Join(home, "backups")); len(entries) != 0 {
		t.Fatalf("heartbeat created backup files: %v", entries)
	}
}
