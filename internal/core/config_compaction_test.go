package core

import "testing"

// TestCompactionConfig_DefaultsOff proves the soak-gated cutover flag defaults
// OFF — with no operator override, the live-turn digest consumption is never
// active (zero live change by default).
func TestCompactionConfig_DefaultsOff(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Compaction.UseDigest {
		t.Fatalf("compaction.use_digest must default to false (soak-gated cutover), got true")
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
