package session

import (
	"testing"

	"roboticus/internal/core"
)

// Authority is resolved ONCE per turn, from the inbound message, before any tool runs.
// A turn that opens benignly therefore keeps operator privileges after the agent reads a
// hostile page, and every remaining tool call is evaluated at that authority. Reading
// hostile content must never be SAFER than being sent it: DowngradeAuthority caps the
// live turn at the same ceiling the pipeline applies to hostile inbound text.
func TestDowngradeAuthority_CapsLiveTurnAndClaim(t *testing.T) {
	s := &Session{
		ID:            "s1",
		Authority:     core.AuthorityOperator,
		SecurityClaim: &core.SecurityClaim{Authority: core.AuthorityOperator},
	}
	if !s.DowngradeAuthority(core.AuthorityExternal) {
		t.Fatal("downgrade from Operator to External must report a change")
	}
	if s.Authority != core.AuthorityExternal {
		t.Errorf("session authority = %v, want External", s.Authority)
	}
	// The claim is what downstream policy reads; leaving it stale would make the
	// downgrade cosmetic.
	if s.SecurityClaim.Authority != core.AuthorityExternal {
		t.Errorf("claim authority = %v, want External", s.SecurityClaim.Authority)
	}
	if !s.SecurityClaim.ThreatDowngraded {
		t.Error("claim must record ThreatDowngraded so an RCA can see WHY authority dropped")
	}
}

// A downgrade must never be an escalation path: hostile page content that somehow
// reaches this call with a HIGHER ceiling must not raise a low-authority turn.
func TestDowngradeAuthority_NeverEscalates(t *testing.T) {
	s := &Session{ID: "s2", Authority: core.AuthorityExternal}
	if s.DowngradeAuthority(core.AuthorityOperator) {
		t.Fatal("must report no change when the ceiling is above current authority")
	}
	if s.Authority != core.AuthorityExternal {
		t.Fatalf("authority escalated to %v; downgrade must be lower-only", s.Authority)
	}
}
