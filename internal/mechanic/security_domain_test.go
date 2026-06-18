package mechanic

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// TestSecurityDomain_ProposesAnomalyNeverMutates seeds a protected-path anomaly
// (a configured protected path that does not resolve / is absurdly overbroad)
// and proves the security domain REPORTS it as a Proposed finding. CRITICAL:
// even with apply=true (confirmed), the domain applies NOTHING — report-and-
// propose only, never a security mutation.
func TestSecurityDomain_ProposesAnomalyNeverMutates(t *testing.T) {
	ctx := context.Background()

	cfg := &core.Config{}
	// An overbroad protected path ("/") is an anomaly the domain reports.
	cfg.Security.ProtectedPaths = []string{"/"}
	// Isolate the keystore home to a temp dir; never touch the operator's home.
	cfg.Database.Path = filepath.Join(t.TempDir(), "state.db")

	d := securityDomain{cfg: cfg}

	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(prop.Applied) != 0 {
		t.Fatalf("security domain must never apply, got %d applied: %+v", len(prop.Applied), prop.Applied)
	}
	if len(prop.Proposed) == 0 {
		t.Fatalf("expected the overbroad protected-path anomaly to be proposed, got none")
	}
	if !actionMentions(prop.Proposed, "/") {
		t.Fatalf("expected the overbroad protected path in proposal, got %+v", prop.Proposed)
	}

	// CRITICAL: apply=true (confirmed) STILL applies nothing.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply Repair: %v", err)
	}
	if len(appl.Applied) != 0 {
		t.Fatalf("security domain MUST NOT mutate even when apply=true; got %d applied: %+v", len(appl.Applied), appl.Applied)
	}
	if len(appl.Proposed) == 0 {
		t.Fatalf("apply=true must keep findings as Proposed (report-only), got none")
	}
}

// TestSecurityDomain_HealthyProposesNothing proves a sane posture (resolvable
// protected path, openable keystore home) proposes nothing.
func TestSecurityDomain_HealthyProposesNothing(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()

	cfg := &core.Config{}
	// A normal, resolvable protected path under a temp home.
	cfg.Security.ProtectedPaths = []string{filepath.Join(home, "secrets")}
	// Point the instance dir at the temp home (InstanceDir derives from the DB
	// path's directory) so the keystore opens against an isolated home, never the
	// operator's real ~/.roboticus.
	cfg.Database.Path = filepath.Join(home, "state.db")

	d := securityDomain{cfg: cfg}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if len(rep.Proposed) != 0 {
		t.Fatalf("healthy posture must propose nothing, got %+v", rep.Proposed)
	}
}
