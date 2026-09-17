package wallet

import (
	"math"
	"strings"
	"testing"
)

func TestTreasuryPolicy_CheckPerPayment(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 50.0})
	if err := p.CheckPerPayment(MoneyFromCents(4900)); err != nil {
		t.Errorf("49 should be under 50 cap: %v", err)
	}
	if err := p.CheckPerPayment(MoneyFromCents(5100)); err == nil {
		t.Error("51 should exceed 50 cap")
	}
}

func TestTreasuryPolicy_CheckHourlyLimit(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{HourlyTransferLimit: 100.0})
	if err := p.CheckHourlyLimit(MoneyFromCents(5000), MoneyFromCents(2500)); err != nil {
		t.Errorf("50+25=75 should be under 100: %v", err)
	}
	if err := p.CheckHourlyLimit(MoneyFromCents(8000), MoneyFromCents(2500)); err == nil {
		t.Error("80+25=105 should exceed 100")
	}
}

func TestTreasuryPolicy_CheckDailyLimit(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{DailyTransferLimit: 500.0})
	if err := p.CheckDailyLimit(MoneyFromCents(40000), MoneyFromCents(5000)); err != nil {
		t.Errorf("400+50=450 should be under 500: %v", err)
	}
	if err := p.CheckDailyLimit(MoneyFromCents(48000), MoneyFromCents(3000)); err == nil {
		t.Error("480+30=510 should exceed 500")
	}
}

func TestTreasuryPolicy_CheckMinimumReserve(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{MinimumReserve: 10.0})
	if err := p.CheckMinimumReserve(MoneyFromCents(10000)); err != nil {
		t.Errorf("100 should maintain 10 reserve: %v", err)
	}
	if err := p.CheckMinimumReserve(MoneyFromCents(500)); err == nil {
		t.Error("5 should violate 10 reserve")
	}
}

func TestValidateTreasuryConfig(t *testing.T) {
	// Valid config.
	if err := ValidateTreasuryConfig(TreasuryConfig{
		PerPaymentCap: 50, HourlyTransferLimit: 100, DailyTransferLimit: 500,
		MinimumReserve: 10, DailyInferenceBudget: 20,
	}); err != nil {
		t.Errorf("valid config should pass: %v", err)
	}

	// Zero values are fine (means no limit).
	if err := ValidateTreasuryConfig(TreasuryConfig{}); err != nil {
		t.Errorf("zero config should pass: %v", err)
	}

	// Negative per-payment cap.
	if err := ValidateTreasuryConfig(TreasuryConfig{PerPaymentCap: -1}); err == nil {
		t.Error("negative PerPaymentCap should fail")
	}

	// Negative hourly limit.
	if err := ValidateTreasuryConfig(TreasuryConfig{HourlyTransferLimit: -5}); err == nil {
		t.Error("negative HourlyTransferLimit should fail")
	}

	// Negative daily limit.
	if err := ValidateTreasuryConfig(TreasuryConfig{DailyTransferLimit: -10}); err == nil {
		t.Error("negative DailyTransferLimit should fail")
	}

	// Negative minimum reserve.
	if err := ValidateTreasuryConfig(TreasuryConfig{MinimumReserve: -1}); err == nil {
		t.Error("negative MinimumReserve should fail")
	}

	// Negative inference budget.
	if err := ValidateTreasuryConfig(TreasuryConfig{DailyInferenceBudget: -0.5}); err == nil {
		t.Error("negative DailyInferenceBudget should fail")
	}
}

func TestTreasuryPolicy_Config(t *testing.T) {
	cfg := TreasuryConfig{
		PerPaymentCap:       25.0,
		HourlyTransferLimit: 100.0,
		DailyTransferLimit:  500.0,
		MinimumReserve:      10.0,
	}
	p := NewTreasuryPolicy(cfg)
	got := p.Config()
	if got.PerPaymentCap != 25.0 {
		t.Errorf("cap = %f", got.PerPaymentCap)
	}
}

// TestTreasuryPolicy_Boundaries pins the exact-cap edge: a payment EQUAL to the
// cap is allowed, one cent over is rejected. The WHY: an off-by-one at the money
// boundary is the difference between honoring and silently overspending a limit.
func TestTreasuryPolicy_Boundaries(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 25.0})
	if err := p.CheckPerPayment(MoneyFromCents(2500)); err != nil {
		t.Errorf("payment exactly at cap must be allowed: %v", err)
	}
	if err := p.CheckPerPayment(MoneyFromCents(2501)); err == nil {
		t.Error("payment one cent over cap must be rejected")
	}
}

// TestTreasuryPolicy_AccumulationExact verifies the hourly accumulation compares
// recentTotal+newAmount against the cap with cent-exact arithmetic — a sum that
// lands exactly on the cap is allowed, one cent over is rejected. Money's int64
// addition cannot drift the way repeated float addition can.
func TestTreasuryPolicy_AccumulationExact(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{HourlyTransferLimit: 100.0})
	// 99.99 already spent + 0.01 = exactly 100.00 → allowed.
	if err := p.CheckHourlyLimit(MoneyFromCents(9999), MoneyFromCents(1)); err != nil {
		t.Errorf("sum exactly at limit must be allowed: %v", err)
	}
	// 99.99 + 0.02 = 100.01 → rejected.
	if err := p.CheckHourlyLimit(MoneyFromCents(9999), MoneyFromCents(2)); err == nil {
		t.Error("sum one cent over limit must be rejected")
	}
}

// TestValidateTreasuryConfig_RejectsNonFinite ensures a NaN/Inf cap fails loud
// at validation rather than silently disabling a limit at policy construction.
func TestValidateTreasuryConfig_RejectsNonFinite(t *testing.T) {
	if err := ValidateTreasuryConfig(TreasuryConfig{PerPaymentCap: math.NaN()}); err == nil {
		t.Error("NaN cap must be rejected by validation")
	}
	if err := ValidateTreasuryConfig(TreasuryConfig{DailyTransferLimit: math.Inf(1)}); err == nil {
		t.Error("Inf cap must be rejected by validation")
	}
}

// A cap the operator states is the tightest one expressible must not become the
// absence of a cap. Money is int64 cents and 0 encodes "no limit (disabled)", so
// any positive dollar amount under half a cent quantizes to 0 and every Check*
// method short-circuits on IsZero(). The failure is silent, it is on irreversible
// on-chain spend, and it inverts the operator's intent completely: the tighter the
// limit they ask for, the sooner it disappears.
func TestValidateTreasuryConfig_RejectsACapThatQuantizesToNoLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cfg   TreasuryConfig
		field string
	}{
		{"per payment", TreasuryConfig{PerPaymentCap: 0.004}, "per_payment_cap"},
		{"hourly", TreasuryConfig{HourlyTransferLimit: 0.001}, "hourly_transfer_limit"},
		{"daily", TreasuryConfig{DailyTransferLimit: 0.0049}, "daily_transfer_limit"},
		{"reserve", TreasuryConfig{MinimumReserve: 0.002}, "minimum_reserve"},
		{"inference budget", TreasuryConfig{DailyInferenceBudget: 0.003}, "daily_inference_budget"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTreasuryConfig(tc.cfg)
			if err == nil {
				// Prove the claim rather than asserting it: show the value really does
				// become the disabled sentinel, so a future reader can see why this
				// rejection is not pedantry about rounding.
				p := NewTreasuryPolicy(tc.cfg)
				t.Fatalf("%s accepted a cap that becomes no cap; perPaymentCap.IsZero()=%v",
					tc.field, p.perPaymentCap.IsZero())
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error must name the offending field, got: %v", err)
			}
		})
	}

	// The boundary is a real cap and must still be accepted: half a cent rounds UP
	// to 1 cent, so it is expressible and is not the disabled sentinel.
	if err := ValidateTreasuryConfig(TreasuryConfig{PerPaymentCap: 0.005}); err != nil {
		t.Errorf("0.005 rounds to 1 cent and is a valid cap, got: %v", err)
	}
	// And an explicit zero stays the documented way to disable a limit.
	if err := ValidateTreasuryConfig(TreasuryConfig{PerPaymentCap: 0}); err != nil {
		t.Errorf("0 must remain the deliberate way to disable a limit, got: %v", err)
	}
}
