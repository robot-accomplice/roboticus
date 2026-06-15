package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"testing"
)

// ---------------------------------------------------------------------------
// treasury.go — zero-config and edge cases
// ---------------------------------------------------------------------------

func TestTreasuryPolicy_ZeroConfig_AllowsEverything(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{})
	if err := p.CheckPerPayment(MoneyFromCents(99999900)); err != nil {
		t.Errorf("zero cap should allow any payment: %v", err)
	}
	if err := p.CheckHourlyLimit(MoneyFromCents(99999900), MoneyFromCents(99999900)); err != nil {
		t.Errorf("zero hourly limit should allow: %v", err)
	}
	if err := p.CheckDailyLimit(MoneyFromCents(99999900), MoneyFromCents(99999900)); err != nil {
		t.Errorf("zero daily limit should allow: %v", err)
	}
	if err := p.CheckMinimumReserve(MoneyZero()); err != nil {
		t.Errorf("zero reserve should allow: %v", err)
	}
}

func TestTreasuryPolicy_DailyInferenceBudget(t *testing.T) {
	cfg := TreasuryConfig{DailyInferenceBudget: 50.0}
	p := NewTreasuryPolicy(cfg)
	if p.Config().DailyInferenceBudget != 50.0 {
		t.Errorf("inference budget = %f", p.Config().DailyInferenceBudget)
	}
}
