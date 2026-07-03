package admin

import (
	"testing"

	"roboticus/internal/mechanic"
)

// TestMechanicAutonomicCommandReachable guards the empty-seam this command closes: the
// autonomic conclude->recommend->ACT loop previously had NO operator entry point that
// passed Apply+Confirmed for its domains, so following the heartbeat's advice applied
// nothing. This asserts `mechanic autonomic` is a registered subcommand and that it drives
// exactly the two writable propose-only domains (memory-pressure ctx_size, tool-bloat
// top_k) — not the advisory-only model-fit domain, which never writes.
func TestMechanicAutonomicCommandReachable(t *testing.T) {
	var found bool
	for _, c := range mechanicCmd.Commands() {
		if c.Name() == "autonomic" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("`mechanic autonomic` is not registered — the autonomic ACT path is operator-unreachable")
	}

	has := map[string]bool{}
	for _, d := range autonomicApplyDomains {
		has[d] = true
	}
	if !has[mechanic.DomainAutonomic] {
		t.Errorf("apply domains must include %q, got %v", mechanic.DomainAutonomic, autonomicApplyDomains)
	}
	if !has[mechanic.DomainToolBloat] {
		t.Errorf("apply domains must include %q, got %v", mechanic.DomainToolBloat, autonomicApplyDomains)
	}
	if has[mechanic.DomainModelFit] {
		t.Errorf("model-fit is advisory-only (never writes) and must not be an apply domain, got %v", autonomicApplyDomains)
	}
}
