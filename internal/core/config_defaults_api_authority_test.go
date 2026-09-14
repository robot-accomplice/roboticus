// Code organization: part of package core, split by responsibility (~500-line cap).

package core

import "testing"

// TestDefaultAPIAuthority_IsPeerNotOperator pins the authority the least-authenticated surface
// ships with.
//
// The HTTP API cannot be authenticated at all today (KOP-202 (#450)): APIKeyAuth admits any loopback caller
// when no key is configured, which is the default, and server.api_key is not wired to the
// middleware. It is also reachable by anything on the network whenever server.bind is widened.
// Shipping it at Operator therefore gave the WEAKEST surface the STRONGEST authority, and Operator
// clears every tier of the policy engine's authority rule -- so a package postinstall script, a
// browser extension's native host, or a compromised shell reached bash, config_set and wallet
// spend with no credential and no approval.
//
// Peer keeps read and reasoning work intact and requires a surface that actually establishes who
// is asking before a dangerous tool runs. The CLI, the TUI and the dashboard's control channel all
// resolve through AuthorityControlSurface and are unaffected by this.
//
// This is a DEFAULT, not a ceiling: an operator who wants the old behavior sets
// security.api_authority explicitly. The point is that the default stops deciding it for them.
func TestDefaultAPIAuthority_IsPeerNotOperator(t *testing.T) {
	got := DefaultConfig().Security.APIAuthority
	if got != "Peer" {
		t.Errorf("default security.api_authority = %q, want \"Peer\". Raising this hands operator "+
			"authority to a surface that cannot say who is calling; if that is genuinely intended, "+
			"it needs the API authentication work in KOP-202 (#450) to land first", got)
	}
}

// The control surfaces must NOT be lowered with it: they are how an operator actually works, and
// they establish identity by construction (loopback-gated, first-party, non-network).
func TestDefaultAuthorities_ControlSurfacesAreUnaffected(t *testing.T) {
	sec := DefaultConfig().Security
	if sec.TrustedAuthority != "Operator" {
		t.Errorf("trusted_authority = %q, want \"Operator\": lowering the API must not lower the "+
			"explicitly trusted sender path with it", sec.TrustedAuthority)
	}
	if sec.AllowlistAuthority != "Peer" {
		t.Errorf("allowlist_authority = %q, want \"Peer\"", sec.AllowlistAuthority)
	}
}
