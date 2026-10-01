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

// TestAPIAuthority_EveryFallbackIsTheShippedDefault closes the paths around the default above.
//
// Lowering the shipped default to Peer changed one of four places that decide the API's authority.
// The other three still said Operator: the claim resolver's fallback for an UNSET field
// (DefaultClaimSecurityConfig, which an explicit api_authority = "" or a nil config reaches), the
// load-time heal of an unrecognised value, and the repair tool's proposal for that value. So an
// operator who typed api_authority = "peer-only" to LOWER the API was healed UP to Operator, and an
// empty field resolved to Operator. A fallback must never grant more than the shipped default.
func TestAPIAuthority_EveryFallbackIsTheShippedDefault(t *testing.T) {
	shipped, ok := ParseAuthorityLevel(DefaultConfig().Security.APIAuthority)
	if !ok {
		t.Fatalf("shipped api_authority %q does not parse", DefaultConfig().Security.APIAuthority)
	}

	if got := ClaimSecurityConfigFromConfig(nil).APIAuthority; got != shipped {
		t.Errorf("nil config resolves the API to %v, want the shipped %v", got, shipped)
	}
	unset := DefaultConfig()
	unset.Security.APIAuthority = ""
	if got := ClaimSecurityConfigFromConfig(&unset).APIAuthority; got != shipped {
		t.Errorf("api_authority = \"\" resolves the API to %v, want the shipped %v", got, shipped)
	}

	invalid := DefaultConfig()
	invalid.Security.APIAuthority = "peer-only"
	invalid.healSecurityAuthorities()
	if invalid.Security.APIAuthority != DefaultConfig().Security.APIAuthority {
		t.Errorf("an unrecognised api_authority heals to %q, want the shipped %q",
			invalid.Security.APIAuthority, DefaultConfig().Security.APIAuthority)
	}

	broken := DefaultConfig()
	broken.Security.APIAuthority = "peer-only"
	for _, r := range proposedConfigRepairsFor(broken) {
		if r.Field == "security.api_authority" && r.Proposed != DefaultConfig().Security.APIAuthority {
			t.Errorf("repair proposes api_authority %q, want the shipped %q", r.Proposed, DefaultConfig().Security.APIAuthority)
		}
	}
}

// The same holds for the other two claim authorities: one table of shipped defaults, read by the
// resolver, the heal and the repair alike, so a future change to a default cannot leave a fallback
// behind as this one did.
func TestClaimAuthorities_UnsetFieldsResolveToShippedDefaults(t *testing.T) {
	shipped := DefaultConfig().Security
	unset := DefaultConfig()
	unset.Security.AllowlistAuthority, unset.Security.TrustedAuthority, unset.Security.APIAuthority = "", "", ""
	got := ClaimSecurityConfigFromConfig(&unset)
	for _, c := range []struct {
		name string
		want string
		got  AuthorityLevel
	}{
		{"allowlist_authority", shipped.AllowlistAuthority, got.AllowlistAuthority},
		{"trusted_authority", shipped.TrustedAuthority, got.TrustedAuthority},
		{"api_authority", shipped.APIAuthority, got.APIAuthority},
	} {
		if want, _ := ParseAuthorityLevel(c.want); c.got != want {
			t.Errorf("unset %s resolves to %v, want the shipped %v", c.name, c.got, want)
		}
	}
}
