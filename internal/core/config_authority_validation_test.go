package core

import (
	"errors"
	"testing"
)

// baseValidConfig returns a minimal Config that passes Validate() so authority
// tests isolate the authority validator.
func baseValidConfigForAuthority() *Config {
	c := DefaultConfig()
	return &c
}

// TestValidateSecurityAuthorities_AcceptsValidNames proves each of the three
// authority config strings accepts every settable authority name (incl. the
// Creator alias) without error.
func TestValidateSecurityAuthorities_AcceptsValidNames(t *testing.T) {
	for _, name := range ValidAuthorityNames() {
		c := baseValidConfigForAuthority()
		c.Security.AllowlistAuthority = name
		c.Security.TrustedAuthority = name
		c.Security.APIAuthority = name
		if err := c.validateSecurityAuthorities(); err != nil {
			t.Errorf("valid authority %q rejected: %v", name, err)
		}
	}
}

// TestValidateSecurityAuthorities_RejectsUnknown proves an unknown value
// (including the phantom "None") fails validation with a clear ErrConfig.
func TestValidateSecurityAuthorities_RejectsUnknown(t *testing.T) {
	cases := []struct {
		field string
		set   func(*Config)
	}{
		{"allowlist_authority", func(c *Config) { c.Security.AllowlistAuthority = "None" }},
		{"trusted_authority", func(c *Config) { c.Security.TrustedAuthority = "bogus" }},
		{"api_authority", func(c *Config) { c.Security.APIAuthority = "owner" }},
	}
	for _, tc := range cases {
		c := baseValidConfigForAuthority()
		tc.set(c)
		err := c.validateSecurityAuthorities()
		if err == nil {
			t.Errorf("%s with invalid value should fail validation", tc.field)
			continue
		}
		if !errors.Is(err, ErrConfig) {
			t.Errorf("%s error should wrap ErrConfig; got %v", tc.field, err)
		}
	}
}

// TestValidateSecurityAuthorities_EmptyOK proves empty (unset) fields validate —
// they default at resolve time to the hardcoded levels.
func TestValidateSecurityAuthorities_EmptyOK(t *testing.T) {
	c := baseValidConfigForAuthority()
	c.Security.AllowlistAuthority = ""
	c.Security.TrustedAuthority = ""
	c.Security.APIAuthority = ""
	if err := c.validateSecurityAuthorities(); err != nil {
		t.Errorf("empty authority fields should validate; got %v", err)
	}
}

// TestClaimSecurityConfigFromConfig_InertToLive is the decisive proof that the
// config strings are no longer inert: a config whose trusted_authority is set to
// a NON-default level (Peer instead of the default Operator) produces a
// ClaimSecurityConfig that REFLECTS the config, not the hardcoded default.
// Before the wiring this value was dropped on the floor and the resolver always
// used DefaultClaimSecurityConfig().TrustedAuthority == Operator.
func TestClaimSecurityConfigFromConfig_InertToLive(t *testing.T) {
	c := baseValidConfigForAuthority()
	c.Security.AllowlistAuthority = "Operator" // default is Peer
	c.Security.TrustedAuthority = "Peer"       // default is Operator
	c.Security.APIAuthority = "External"       // default is Operator
	c.Security.ThreatCautionCeiling = "Peer"   // default is External

	sec := ClaimSecurityConfigFromConfig(c)

	if sec.AllowlistAuthority != AuthorityOperator {
		t.Errorf("allowlist_authority=Operator should set AuthorityOperator; got %v", sec.AllowlistAuthority)
	}
	if sec.TrustedAuthority != AuthorityPeer {
		t.Errorf("trusted_authority=Peer should set AuthorityPeer (not the hardcoded Operator); got %v", sec.TrustedAuthority)
	}
	if sec.APIAuthority != AuthorityExternal {
		t.Errorf("api_authority=External should set AuthorityExternal; got %v", sec.APIAuthority)
	}
	// threat_caution_ceiling is now live too: the operator's configured ceiling must reach the
	// resolver, not be dropped to the hardcoded External default (the wired-but-inert seam the
	// v1.6.0 re-poll found). Validation bounds it below Operator, so this can never escalate.
	if sec.ThreatCautionCeiling != AuthorityPeer {
		t.Errorf("threat_caution_ceiling=Peer should set AuthorityPeer (not the hardcoded External); got %v", sec.ThreatCautionCeiling)
	}
	// Fields not exposed in config keep their defaults.
	def := DefaultClaimSecurityConfig()
	if sec.OperatorAuthority != def.OperatorAuthority {
		t.Errorf("OperatorAuthority should keep default %v; got %v", def.OperatorAuthority, sec.OperatorAuthority)
	}
}

// TestClaimSecurityConfigFromConfig_EmptyDefaults proves empty config fields
// preserve today's hardcoded behavior (the capability-preserving requirement).
func TestClaimSecurityConfigFromConfig_EmptyDefaults(t *testing.T) {
	c := baseValidConfigForAuthority()
	c.Security.AllowlistAuthority = ""
	c.Security.TrustedAuthority = ""
	c.Security.APIAuthority = ""

	sec := ClaimSecurityConfigFromConfig(c)
	def := DefaultClaimSecurityConfig()
	if sec != def {
		t.Errorf("empty config must yield DefaultClaimSecurityConfig(); got %+v want %+v", sec, def)
	}
}
