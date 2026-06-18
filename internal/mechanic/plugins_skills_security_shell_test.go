package mechanic

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/testutil"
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
	staleDays := 30
	staleUsed := time.Now().UTC().AddDate(0, 0, -(staleDays + 5)).Format(skillTimeLayout)
	insertSkill(t, store, "s-stale", "stale-skill", 1, staleUsed)

	cfg := &core.Config{}
	cfg.Plugins.Dir = pluginsDir
	cfg.Learning.StaleProceduralDays = staleDays
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Security.ProtectedPaths = []string{"/"}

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

// TestShell_Security_ApplyConfirmedStillNeverMutates proves the security domain's
// hard invariant survives the full shell apply path: even Apply=true+Confirmed
// (the only way a propose-only domain writes) yields NO applied actions for the
// security domain — it is report-only by construction.
func TestShell_Security_ApplyConfirmedStillNeverMutates(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Security.ProtectedPaths = []string{"/"}

	rep, err := RunMechanic(ctx, Deps{Config: cfg}, Options{
		Domains:   []string{DomainSecurity},
		Apply:     true,
		Confirmed: true,
	})
	if err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}
	if applied := rep.AutoApplied(); len(applied) != 0 {
		t.Fatalf("security domain MUST NOT mutate even via confirmed apply; got %+v", applied)
	}
	if len(rep.Proposed()) == 0 {
		t.Fatalf("security domain must keep findings as Proposed under confirmed apply")
	}
}
