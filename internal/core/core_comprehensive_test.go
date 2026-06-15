// Code organization: test file split by responsibility (~500-line cap).

package core

import (
	"errors"
	"testing"
)

// ---------------------------------------------------------------------------
// config.go — Validate comprehensive branch coverage
// ---------------------------------------------------------------------------

func TestValidate_DefaultConfigIsValid(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should be valid: %v", err)
	}
}

func TestValidate_EmptyPrimaryModel(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Primary = ""
	err := cfg.Validate()
	if err == nil || !errors.Is(err, ErrConfig) {
		t.Errorf("empty primary model should be invalid: %v", err)
	}
}

func TestValidate_EmptyDatabasePath(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Database.Path = ""
	err := cfg.Validate()
	if err == nil || !errors.Is(err, ErrConfig) {
		t.Errorf("empty database path should be invalid: %v", err)
	}
}

func TestValidate_InvalidServerBind(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Bind = "not-an-ip"
	err := cfg.Validate()
	if err == nil {
		t.Error("invalid bind address should fail validation")
	}
}

func TestValidate_ServerBind_Localhost(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Bind = "localhost"
	if err := cfg.Validate(); err != nil {
		t.Errorf("localhost should be valid bind: %v", err)
	}
}

func TestValidate_ServerBind_ValidIP(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Bind = "0.0.0.0"
	if err := cfg.Validate(); err != nil {
		t.Errorf("0.0.0.0 should be valid bind: %v", err)
	}
}

func TestValidate_CronMaxConcurrency(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Server.CronMaxConcurrency = 0
	if err := cfg.Validate(); err == nil {
		t.Error("cron_max_concurrency=0 should be invalid")
	}

	cfg.Server.CronMaxConcurrency = 17
	if err := cfg.Validate(); err == nil {
		t.Error("cron_max_concurrency=17 should be invalid")
	}

	cfg.Server.CronMaxConcurrency = 16
	if err := cfg.Validate(); err != nil {
		t.Errorf("cron_max_concurrency=16 should be valid: %v", err)
	}
}

func TestValidate_EmptyAgentID(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Agent.ID = ""
	if err := cfg.Validate(); err == nil {
		t.Error("empty agent.id should be invalid")
	}
}

func TestValidate_EmptyAgentName(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Agent.Name = ""
	if err := cfg.Validate(); err == nil {
		t.Error("empty agent.name should be invalid")
	}
}

func TestValidate_ZeroAutonomyTurns(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Agent.AutonomyMaxReactTurns = 0
	if err := cfg.Validate(); err == nil {
		t.Error("zero autonomy turns should be invalid")
	}
}

func TestValidate_ZeroAutonomyDuration(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Agent.AutonomyMaxTurnDurationSecs = 0
	if err := cfg.Validate(); err == nil {
		t.Error("zero autonomy duration should be invalid")
	}
}

func TestValidate_SessionScopeMode(t *testing.T) {
	cfg := DefaultConfig()

	for _, mode := range []string{"agent", "peer", "group"} {
		cfg.Session.ScopeMode = mode
		if err := cfg.Validate(); err != nil {
			t.Errorf("scope_mode=%q should be valid: %v", mode, err)
		}
	}

	cfg.Session.ScopeMode = "invalid"
	if err := cfg.Validate(); err == nil {
		t.Error("invalid scope_mode should fail")
	}
}

func TestValidate_MemoryBudgetsSum(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Memory.WorkingBudget = 50 // total 50+25+20+15+10 = 120
	if err := cfg.Validate(); err == nil {
		t.Error("memory budgets not summing to 100 should be invalid")
	}
}

func TestValidate_TreasuryPerPaymentCap(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Treasury.PerPaymentCap = 0
	if err := cfg.Validate(); err == nil {
		t.Error("per_payment_cap=0 should be invalid")
	}
}

func TestValidate_TreasuryMinimumReserve(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Treasury.MinimumReserve = -1
	if err := cfg.Validate(); err == nil {
		t.Error("negative minimum_reserve should be invalid")
	}
}

func TestValidate_SecurityDenyOnEmptyAllowlistFalseAllowed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Security.Filesystem.DenyOnEmptyAllowlist = false
	if err := cfg.Validate(); err != nil {
		t.Errorf("deny_on_empty_allowlist=false should validate: %v", err)
	}
}

func TestValidate_ScriptAllowedPathsMustBeAbsolute(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Security.ScriptAllowedPaths = []string{"relative/path"}
	if err := cfg.Validate(); err == nil {
		t.Error("relative script_allowed_paths should be invalid")
	}
}

func TestValidate_ScriptAllowedPathsAbsolute(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Security.ScriptAllowedPaths = []string{t.TempDir()}
	if err := cfg.Validate(); err != nil {
		t.Errorf("absolute script_allowed_paths should be valid: %v", err)
	}
}

func TestValidate_RoutingMode(t *testing.T) {
	cfg := DefaultConfig()
	validModes := []string{"primary", "fallback", "auto", "routed", "metascore", ""}
	for _, m := range validModes {
		cfg.Models.Routing.Mode = m
		if err := cfg.Validate(); err != nil {
			t.Errorf("routing mode=%q should be valid: %v", m, err)
		}
	}

	cfg.Models.Routing.Mode = "garbage"
	if err := cfg.Validate(); err == nil {
		t.Error("invalid routing mode should fail")
	}
}

func TestValidate_ConfidenceThreshold(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Models.Routing.ConfidenceThreshold = -0.1
	if err := cfg.Validate(); err == nil {
		t.Error("negative confidence_threshold should be invalid")
	}

	cfg.Models.Routing.ConfidenceThreshold = 1.1
	if err := cfg.Validate(); err == nil {
		t.Error("confidence_threshold > 1 should be invalid")
	}
}

func TestValidate_AccuracyFloor(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Models.Routing.AccuracyFloor = -0.1
	if err := cfg.Validate(); err == nil {
		t.Error("negative accuracy_floor should be invalid")
	}

	cfg.Models.Routing.AccuracyFloor = 1.1
	if err := cfg.Validate(); err == nil {
		t.Error("accuracy_floor > 1 should be invalid")
	}
}

func TestValidate_LatencyBudgetFraction(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Models.Routing.LatencyBudgetFraction = -0.1
	if err := cfg.Validate(); err == nil {
		t.Error("negative latency_budget_fraction should be invalid")
	}
}

func TestValidate_CanaryFraction(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Models.Routing.CanaryFraction = 1.5
	if err := cfg.Validate(); err == nil {
		t.Error("canary_fraction > 1 should be invalid")
	}

	// canary_fraction > 0 requires canary_model.
	cfg.Models.Routing.CanaryFraction = 0.1
	cfg.Models.Routing.CanaryModel = ""
	if err := cfg.Validate(); err == nil {
		t.Error("canary_fraction without canary_model should be invalid")
	}

	// canary_model set requires canary_fraction > 0.
	cfg.Models.Routing.CanaryFraction = 0
	cfg.Models.Routing.CanaryModel = "test-model"
	if err := cfg.Validate(); err == nil {
		t.Error("canary_model without canary_fraction should be invalid")
	}

	// Both set should be valid.
	cfg.Models.Routing.CanaryFraction = 0.1
	cfg.Models.Routing.CanaryModel = "test-model"
	if err := cfg.Validate(); err != nil {
		t.Errorf("valid canary config should pass: %v", err)
	}
}

func TestValidate_BlockedModels(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Models.Routing.BlockedModels = []string{""}
	if err := cfg.Validate(); err == nil {
		t.Error("empty string in blocked_models should be invalid")
	}

	cfg.Models.Routing.CanaryFraction = 0.1
	cfg.Models.Routing.CanaryModel = "canary-model"
	cfg.Models.Routing.BlockedModels = []string{"canary-model"}
	if err := cfg.Validate(); err == nil {
		t.Error("canary_model in blocked_models should be invalid")
	}
}

func TestValidate_PerProviderTimeout(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Routing.PerProviderTimeoutSecs = 3
	if err := cfg.Validate(); err == nil {
		t.Error("per_provider_timeout < 5 should be invalid")
	}
}

func TestValidate_MaxTotalInferenceSecs(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Routing.PerProviderTimeoutSecs = 30
	cfg.Models.Routing.MaxTotalInferenceSecs = 10 // less than per-provider
	if err := cfg.Validate(); err == nil {
		t.Error("max_total_inference < per_provider should be invalid")
	}
}

func TestValidate_ThreatCautionCeiling(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Security.ThreatCautionCeiling = "Safe"
	if err := cfg.Validate(); err != nil {
		t.Errorf("Safe ceiling should be valid: %v", err)
	}

	cfg.Security.ThreatCautionCeiling = "Caution"
	if err := cfg.Validate(); err != nil {
		t.Errorf("Caution ceiling should be valid: %v", err)
	}

	cfg.Security.ThreatCautionCeiling = "Dangerous"
	if err := cfg.Validate(); err != nil {
		t.Errorf("Dangerous ceiling should be valid: %v", err)
	}

	cfg.Security.ThreatCautionCeiling = "External"
	if err := cfg.Validate(); err != nil {
		t.Errorf("External ceiling should be valid: %v", err)
	}

	cfg.Security.ThreatCautionCeiling = "Creator"
	if err := cfg.Validate(); err == nil {
		t.Error("Creator ceiling should be invalid (must be below Creator)")
	}

	cfg.Security.ThreatCautionCeiling = "bogus"
	if err := cfg.Validate(); err == nil {
		t.Error("unknown ceiling should be invalid")
	}
}

func TestValidate_HeartbeatInterval(t *testing.T) {
	cfg := DefaultConfig()

	cfg.Heartbeat.IntervalSeconds = 0 // 0 means disabled, should be valid
	if err := cfg.Validate(); err != nil {
		t.Errorf("heartbeat=0 should be valid: %v", err)
	}

	cfg.Heartbeat.IntervalSeconds = 10 // too low
	if err := cfg.Validate(); err == nil {
		t.Error("heartbeat=10 should be invalid (< 30)")
	}

	cfg.Heartbeat.IntervalSeconds = 30
	if err := cfg.Validate(); err != nil {
		t.Errorf("heartbeat=30 should be valid: %v", err)
	}
}

func TestValidate_Revenue(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Revenue.Enabled = true
	cfg.Revenue.TaxRate = 0.5
	cfg.Revenue.DestinationWallet = ""
	if err := cfg.Validate(); err == nil {
		t.Error("revenue enabled without destination_wallet should be invalid")
	}

	cfg.Revenue.DestinationWallet = "0xabc"
	cfg.Revenue.TaxRate = -0.1
	if err := cfg.Validate(); err == nil {
		t.Error("negative tax_rate should be invalid")
	}

	cfg.Revenue.TaxRate = 1.1
	if err := cfg.Validate(); err == nil {
		t.Error("tax_rate > 1 should be invalid")
	}

	cfg.Revenue.TaxRate = 0.5
	if err := cfg.Validate(); err != nil {
		t.Errorf("valid revenue config should pass: %v", err)
	}
}
