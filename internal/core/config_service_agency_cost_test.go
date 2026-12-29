package core

import (
	"strings"
	"testing"
)

// Operator directive: agency defaults to local with NO fail-to-cloud; enabling cloud
// agency spend is a change the user must CONFIRM, and the confirmation must carry a
// warning about what cloud agency could COST (educate-not-forbid). This pins that the
// 0 -> N cloud-limit change produces a gating, COST-focused warning (not just generic
// authority text) so the config-set confirm path blocks it with that warning.
func TestAuthorityWarnings_EnablingCloudSpendIsCostEducational(t *testing.T) {
	before := DefaultConfig().Agency // CloudTokenDailyLimit == 0 by default (local, no cloud)
	if before.CloudTokenDailyLimit != 0 {
		t.Fatalf("default agency must start local-only (cloud_token_daily_limit==0), got %d", before.CloudTokenDailyLimit)
	}
	after := before
	after.CloudTokenDailyLimit = 50000

	warnings := authorityWarningsFromConfigChange(before, after)
	if len(warnings) == 0 {
		t.Fatal("enabling cloud spend must produce a gating authority warning so the confirm path blocks it")
	}
	joined := strings.ToLower(strings.Join(warnings, " | "))
	for _, want := range []string{"cloud spend", "real money", "autonomous"} {
		if !strings.Contains(joined, want) {
			t.Errorf("enabling cloud agency must warn about COST (missing %q); warnings=%v", want, warnings)
		}
	}
}

// Resuming from a pause restores unasked actions, so it is an authority widening
// and needs the confirmation surface. Pausing is a tightening and does not.
func TestAuthorityWarnings_UnpauseNeedsConfirmation(t *testing.T) {
	paused := DefaultConfig().Agency
	paused.Paused = true
	running := paused
	running.Paused = false
	if w := authorityWarningsFromConfigChange(paused, running); len(w) != 1 {
		t.Fatalf("unpause warnings = %v, want exactly one", w)
	}
	if w := authorityWarningsFromConfigChange(running, paused); len(w) != 0 {
		t.Fatalf("pause warnings = %v, want none", w)
	}
}

func TestAuthorityWarnings_CloudCostLimitAndWindowShrink(t *testing.T) {
	before := DefaultConfig().Agency
	if before.CloudCostDailyLimit != 0 || before.CloudBudgetWindowHours != DefaultAgencyCloudBudgetWindowHours {
		t.Fatalf("unexpected defaults: cost=%v window=%d", before.CloudCostDailyLimit, before.CloudBudgetWindowHours)
	}

	afterCost := before
	afterCost.CloudCostDailyLimit = 2.50
	if w := authorityWarningsFromConfigChange(before, afterCost); len(w) != 1 || !strings.Contains(w[0], "cloud_cost_daily_limit") {
		t.Fatalf("raising cloud_cost_daily_limit warnings = %v, want 1 warning", w)
	}

	afterShrink := before
	afterShrink.CloudBudgetWindowHours = 1
	if w := authorityWarningsFromConfigChange(before, afterShrink); len(w) != 1 || !strings.Contains(w[0], "cloud_budget_window_hours") {
		t.Fatalf("shrinking cloud_budget_window_hours warnings = %v, want 1 warning", w)
	}

	cfg := DefaultConfig()
	cfg.Agency.CloudCostDailyLimit = -0.1
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected negative cloud_cost_daily_limit to fail validation")
	}
	cfg = DefaultConfig()
	cfg.Agency.CloudBudgetWindowHours = -1
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected negative cloud_budget_window_hours to fail validation")
	}
}
