package core

import "testing"

// SecurityRepairs is what the mechanic offers to APPLY on the operator's confirmation.
// It offered `dkim.require_valid` with the detail "require valid DKIM signatures
// (reject unsigned/invalid mail)" -- a repair that told the operator it had just
// closed the inbound-mail authentication hole. Nothing rejected anything: the
// verifier in internal/channel/dkim.go has no production caller.
//
// A repair that claims to fix a hole it does not fix is worse than an absent
// repair, because the operator stops looking. It stays out until dkim.go is wired.
func TestNoRepairClaimsToEnforceDKIMWhileTheVerifierIsUnwired(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DKIM.Enabled = true
	cfg.DKIM.RequireValid = false

	for _, r := range proposedSecurityRepairsFor(cfg) {
		if r.Field == "dkim.require_valid" {
			t.Fatalf("repair %q is still offered (%q); it asserts enforcement that does not exist", r.Field, r.Detail)
		}
	}
}
