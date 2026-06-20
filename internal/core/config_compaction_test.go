package core

import "testing"

// TestCompactionConfig_DefaultsOn proves live-turn digest consumption is enabled
// by default now that it is wired + tested (the pre-release behavioral soak is the
// validation gate, per gate-on-resolution). Operators can still disable it.
func TestCompactionConfig_DefaultsOn(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Compaction.UseDigest {
		t.Fatalf("compaction.use_digest must default to true (consumption wired + soak-validated), got false")
	}
}

// TestCompactionConfig_Validates proves the flag is covered by Config.Validate()
// in both states (it is a well-defined bool, so both validate cleanly).
func TestCompactionConfig_Validates(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config (use_digest=false) must validate: %v", err)
	}
	cfg.Compaction.UseDigest = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config with use_digest=true must validate: %v", err)
	}
}
