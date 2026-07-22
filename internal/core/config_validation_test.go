package core

import (
	"strings"
	"testing"
)

func TestConfig_Validate_DefaultPasses(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultConfig() should pass validation, got: %v", err)
	}
}

// The exact v1.6.0 littlelamb footgun: a route names the bundled chat host but the
// host is not enabled -> must fail validation fast+loud, not degrade silently to a
// fallback/floor (which cost a 600s soak timeout). GGUF is deliberately NOT checked:
// an empty GGUF is valid at config time (the release package-default fills it), so
// requiring it here would brick a legitimate enable=true config.
func TestConfig_Validate_BundledPrimaryRequiresEnabledChatHost(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Primary = BundledChatRoutePrefix + "littlelamb"
	cfg.Models.LocalChatHost.Enable = false
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected coherence error: bundled primary with local_chat_host.enable=false")
	}
	if !strings.Contains(err.Error(), "local_chat_host") || !strings.Contains(err.Error(), "enable") {
		t.Errorf("error must name local_chat_host.enable; got: %v", err)
	}
}

// The legacy bundled-chat/ prefix is held to the same rule (pre-migration configs).
func TestConfig_Validate_LegacyBundledPrimaryRequiresEnabledChatHost(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Primary = LegacyBundledChatRoutePrefix + "littlelamb"
	cfg.Models.LocalChatHost.Enable = false
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected coherence error for legacy bundled prefix with enable=false")
	}
}

// A bundled route in FALLBACKS is held to the same rule.
func TestConfig_Validate_BundledFallbackRequiresEnabledChatHost(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Fallback = []string{BundledChatRoutePrefix + "littlelamb"}
	cfg.Models.LocalChatHost.Enable = false
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "local_chat_host") {
		t.Fatalf("expected coherence error for bundled fallback; got: %v", err)
	}
}

// A bundled route WITH the host enabled is coherent (GGUF empty is fine here).
func TestConfig_Validate_BundledPrimaryEnabledPasses(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Primary = BundledChatRoutePrefix + "littlelamb"
	cfg.Models.LocalChatHost.Enable = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("bundled primary with enable=true must pass, got: %v", err)
	}
}

// A non-bundled primary (the default cloud token) must NOT trip the rule, regardless
// of local_chat_host.enable (which defaults false).
func TestConfig_Validate_NonBundledPrimaryUnaffected(t *testing.T) {
	cfg := DefaultConfig() // primary = claude-sonnet-4-…, enable=false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default (non-bundled primary) must pass: %v", err)
	}
}

func TestConfig_Validate_MemoryBudgetMustSumTo100(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Memory.WorkingBudget = 50 // 50+25+20+15+10 = 120
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation error for memory budget sum != 100")
	}
	if !strings.Contains(err.Error(), "memory budgets must sum to 100") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestConfig_Validate_MemoryBudgetExactly100(t *testing.T) {
	cfg := DefaultConfig()
	// Default is 30+25+20+15+10 = 100, should pass
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected pass with sum=100, got: %v", err)
	}
}

func TestConfig_Validate_MemoryBudgetTolerance(t *testing.T) {
	cfg := DefaultConfig()
	// Within 0.01 tolerance
	cfg.Memory.WorkingBudget = 30.005
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected pass within tolerance, got: %v", err)
	}
}

func TestConfig_DefaultValues_NewFields(t *testing.T) {
	cfg := DefaultConfig()

	// Skills config depth
	if cfg.Skills.ScriptTimeoutSeconds != 30 {
		t.Errorf("expected ScriptTimeoutSeconds=30, got %d", cfg.Skills.ScriptTimeoutSeconds)
	}
	if cfg.Skills.ScriptMaxOutputBytes != 1<<20 {
		t.Errorf("expected ScriptMaxOutputBytes=1MiB, got %d", cfg.Skills.ScriptMaxOutputBytes)
	}
	if len(cfg.Skills.AllowedInterpreters) != 8 {
		t.Errorf("expected 8 allowed interpreters, got %d", len(cfg.Skills.AllowedInterpreters))
	}
	if cfg.Skills.ScriptMaxMemoryBytes != 256<<20 {
		t.Errorf("expected ScriptMaxMemoryBytes=256MiB, got %d", cfg.Skills.ScriptMaxMemoryBytes)
	}

	// Learning config depth
	if cfg.Learning.MinSuccessRatio != 0.7 {
		t.Errorf("expected MinSuccessRatio=0.7, got %f", cfg.Learning.MinSuccessRatio)
	}
	if cfg.Learning.PriorityBoostOnSuccess != 5 {
		t.Errorf("expected PriorityBoostOnSuccess=5, got %d", cfg.Learning.PriorityBoostOnSuccess)
	}
	if cfg.Learning.PriorityDecayOnFailure != 10 {
		t.Errorf("expected PriorityDecayOnFailure=10 (2:1 asymmetry), got %d", cfg.Learning.PriorityDecayOnFailure)
	}
	if cfg.Learning.MaxLearnedSkills != 100 {
		t.Errorf("expected MaxLearnedSkills=100, got %d", cfg.Learning.MaxLearnedSkills)
	}

	// Digest config depth
	if cfg.Digest.MaxTokens != 512 {
		t.Errorf("expected MaxTokens=512, got %d", cfg.Digest.MaxTokens)
	}
	if cfg.Digest.DecayHalfLifeDays != 7.0 {
		t.Errorf("expected DecayHalfLifeDays=7.0, got %f", cfg.Digest.DecayHalfLifeDays)
	}

	// Multimodal size limits
	if cfg.Multimodal.MaxImageSizeBytes != 10<<20 {
		t.Errorf("expected MaxImageSizeBytes=10MiB, got %d", cfg.Multimodal.MaxImageSizeBytes)
	}
	if cfg.Multimodal.MaxAudioSizeBytes != 25<<20 {
		t.Errorf("expected MaxAudioSizeBytes=25MiB, got %d", cfg.Multimodal.MaxAudioSizeBytes)
	}
	if cfg.Voice.STTBackend != DefaultVoiceSTTBackend {
		t.Errorf("expected Voice.STTBackend=openai, got %q", cfg.Voice.STTBackend)
	}
	if cfg.Voice.SampleRate != DefaultVoiceSampleRate {
		t.Errorf("expected Voice.SampleRate=16000, got %d", cfg.Voice.SampleRate)
	}
	if cfg.Camera.RequireConsent != DefaultCameraRequireConsent {
		t.Errorf("expected Camera.RequireConsent=true")
	}
	if cfg.Camera.DefaultRetention != DefaultCameraRetention {
		t.Errorf("expected Camera.DefaultRetention=ephemeral, got %q", cfg.Camera.DefaultRetention)
	}

	// Heartbeat per-domain intervals
	if cfg.Heartbeat.TreasuryIntervalSeconds != 300 {
		t.Errorf("expected TreasuryIntervalSeconds=300, got %d", cfg.Heartbeat.TreasuryIntervalSeconds)
	}
	if cfg.Heartbeat.YieldIntervalSeconds != 600 {
		t.Errorf("expected YieldIntervalSeconds=600, got %d", cfg.Heartbeat.YieldIntervalSeconds)
	}
	if cfg.Heartbeat.MemoryIntervalSeconds != 60 {
		t.Errorf("expected MemoryIntervalSeconds=60, got %d", cfg.Heartbeat.MemoryIntervalSeconds)
	}
}

// The error message (and the generated config reference) promise "must be > 0", but the check
// was == 0, so a NEGATIVE turn limit passed validation while the doc asserted otherwise. The
// self-knowledge substrate must not overstate a guarantee the validator does not enforce.
func TestConfig_Validate_AutonomyLimitsRejectNegatives(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Agent.AutonomyMaxReactTurns = -1
	if err := cfg.Validate(); err == nil {
		t.Error("negative autonomy_max_react_turns must be rejected")
	}
	cfg = DefaultConfig()
	cfg.Agent.AutonomyMaxTurnDurationSecs = -5
	if err := cfg.Validate(); err == nil {
		t.Error("negative autonomy_max_turn_duration_seconds must be rejected")
	}
}
