package core

import (
	"os"
	"path/filepath"
	"testing"
)

// TestValidateSecurityCeiling_SettableAuthorityNames asserts the rewritten
// validator accepts the authority names BELOW the top (External, Peer,
// SelfGenerated) and rejects the top authority (Operator and its legacy alias
// Creator) plus unknown values. This encodes the below-top invariant: a ceiling
// can never cap at Operator authority.
func TestValidateSecurityCeiling_SettableAuthorityNames(t *testing.T) {
	cfg := DefaultConfig()

	for _, v := range []string{"External", "Peer", "SelfGenerated"} {
		cfg.Security.ThreatCautionCeiling = v
		if err := cfg.validateSecurityCeiling(); err != nil {
			t.Errorf("settable ceiling %q should be valid: %v", v, err)
		}
	}

	// Empty passes (default-not-set; runtime falls back to External).
	cfg.Security.ThreatCautionCeiling = ""
	if err := cfg.validateSecurityCeiling(); err != nil {
		t.Errorf("empty ceiling should be valid (unset): %v", err)
	}

	// Top authority is a KNOWN name but rejected as a settable ceiling.
	for _, v := range []string{"Operator", "Creator"} {
		cfg.Security.ThreatCautionCeiling = v
		if err := cfg.validateSecurityCeiling(); err == nil {
			t.Errorf("top-authority ceiling %q must be rejected (cannot cap at top)", v)
		}
	}

	// Unknown / legacy-foreign-schema values are rejected by the validator
	// (the heal layer, not the validator, is what rescues these).
	for _, v := range []string{"medium", "low", "high", "critical", "Safe", "Caution", "Dangerous", "bogus"} {
		cfg.Security.ThreatCautionCeiling = v
		if err := cfg.validateSecurityCeiling(); err == nil {
			t.Errorf("unknown ceiling %q must be rejected by validator", v)
		}
	}
}

// TestNormalizeThreatCautionCeiling_HealsInvalidValues asserts the heal maps any
// invalid/legacy value to the documented default "External" and passes through
// already-valid settable values unchanged.
func TestNormalizeThreatCautionCeiling_HealsInvalidValues(t *testing.T) {
	// Already-valid settable values pass through unchanged.
	for _, v := range []string{"External", "Peer", "SelfGenerated"} {
		got, healed := NormalizeThreatCautionCeiling(v)
		if got != v || healed {
			t.Errorf("valid %q should pass through unchanged, got (%q, healed=%v)", v, got, healed)
		}
	}

	// Invalid/legacy/top/empty values all heal to External.
	for _, v := range []string{"medium", "low", "high", "critical", "Safe", "Caution", "Dangerous", "Creator", "Operator", "", "bogus"} {
		got, healed := NormalizeThreatCautionCeiling(v)
		if got != "External" {
			t.Errorf("invalid %q should heal to External, got %q", v, got)
		}
		// Empty is not a "heal" event in the sense of changing a meaningful value,
		// but anything non-empty-and-invalid must report healed=true.
		if v != "" && !healed {
			t.Errorf("invalid non-empty %q should report healed=true", v)
		}
	}
}

// TestValidate_HealedCeilingValidates is the end-to-end RED→GREEN proof for the
// brick: a config carrying the UI-offered "medium" (and other invalid values)
// fails Validate() BEFORE heal, and validates AFTER NormalizeThreatCautionCeiling.
func TestValidate_HealedCeilingValidates(t *testing.T) {
	for _, bad := range []string{"medium", "low", "high", "critical", "Creator"} {
		cfg := DefaultConfig()
		cfg.Security.ThreatCautionCeiling = bad

		if err := cfg.Validate(); err == nil {
			t.Errorf("pre-heal: config with ceiling %q should fail validation (the brick)", bad)
		}

		healed, _ := NormalizeThreatCautionCeiling(cfg.Security.ThreatCautionCeiling)
		cfg.Security.ThreatCautionCeiling = healed
		if cfg.Security.ThreatCautionCeiling != "External" {
			t.Errorf("post-heal: %q should become External, got %q", bad, cfg.Security.ThreatCautionCeiling)
		}
		if err := cfg.Validate(); err != nil {
			t.Errorf("post-heal: healed config (%q->External) should validate: %v", bad, err)
		}
	}
}

// TestLoadConfigFromFile_HealsBrickedCeiling proves the load path self-heals a
// bricked TOML in-memory: a file with the UI-offered "medium" loads successfully
// (healed to External) and the resulting config validates, so the daemon boots
// and saves validate again without the operator hand-editing TOML.
func TestLoadConfigFromFile_HealsBrickedCeiling(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	toml := `
[models]
primary = "deepseek/deepseek-chat"

[security]
threat_caution_ceiling = "medium"
`
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("LoadConfigFromFile should succeed on bricked ceiling (healed), got: %v", err)
	}
	if cfg.Security.ThreatCautionCeiling != "External" {
		t.Errorf("load path should heal ceiling to External, got %q", cfg.Security.ThreatCautionCeiling)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("loaded+healed config should validate (daemon boots): %v", err)
	}
}
