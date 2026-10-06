package wallet

import (
	"fmt"
	"math"
)

// TreasuryConfig holds spending limit parameters. The fields are float64 dollars
// because this is the config/TOML edge; the policy converts them to Money
// (int64 cents) once at construction so all enforcement arithmetic is exact —
// float dollars are NEVER used for the actual limit comparisons or accumulation.
type TreasuryConfig struct {
	PerPaymentCap        float64 `mapstructure:"per_payment_cap"`        // single payment max ($)
	HourlyTransferLimit  float64 `mapstructure:"hourly_transfer_limit"`  // hourly budget ($)
	DailyTransferLimit   float64 `mapstructure:"daily_transfer_limit"`   // daily budget ($)
	MinimumReserve       float64 `mapstructure:"minimum_reserve"`        // balance floor ($)
	DailyInferenceBudget float64 `mapstructure:"daily_inference_budget"` // LLM spend cap ($)
}

// TreasuryPolicy enforces spending limits using Money (int64 cents) so that
// accumulation (recentTotal + newAmount) and cap comparisons cannot drift the
// way repeated float addition can. A zero cap means "no limit" (disabled).
type TreasuryPolicy struct {
	cfg                  TreasuryConfig
	perPaymentCap        Money
	hourlyTransferLimit  Money
	dailyTransferLimit   Money
	minimumReserve       Money
	dailyInferenceBudget Money
}

// ValidateTreasuryConfig checks that every limit is a finite, non-negative
// amount. It is the gate that lets NewTreasuryPolicy convert to Money
// infallibly: a non-finite or negative cap is rejected loudly here rather than
// silently disabling a money limit downstream.
func ValidateTreasuryConfig(cfg TreasuryConfig) error {
	for _, f := range []struct {
		name  string
		value float64
	}{
		{"per_payment_cap", cfg.PerPaymentCap},
		{"hourly_transfer_limit", cfg.HourlyTransferLimit},
		{"daily_transfer_limit", cfg.DailyTransferLimit},
		{"minimum_reserve", cfg.MinimumReserve},
		{"daily_inference_budget", cfg.DailyInferenceBudget},
	} {
		if math.IsNaN(f.value) || math.IsInf(f.value, 0) {
			return fmt.Errorf("treasury: %s must be a finite amount (got %v)", f.name, f.value)
		}
		if f.value < 0 {
			return fmt.Errorf("treasury: %s must not be negative (got %.2f)", f.name, f.value)
		}
		// A positive amount below half a cent rounds to 0 in moneyFromValidatedDollars,
		// and 0 is this type's encoding for "no limit (disabled)". So the operator who
		// sets the TIGHTEST cap expressible gets NO cap, on irreversible on-chain spend,
		// and every Check* method short-circuits on IsZero() without a word. Reject it
		// rather than silently rounding up: changing an operator's stated money limit to
		// a different number is its own defect, and this is the load path, so the error
		// is seen before anything can spend.
		if f.value > 0 && int64(math.Round(f.value*100.0)) == 0 {
			return fmt.Errorf(
				"treasury: %s is %.6f, which rounds to 0 cents and would be read as "+
					"\"no limit\"; use at least 0.01, or set 0 deliberately to disable the limit",
				f.name, f.value)
		}
	}
	return nil
}

// NewTreasuryPolicy creates a treasury policy from config. The config is assumed
// to have passed ValidateTreasuryConfig (finite, non-negative), so the dollar→
// cents conversion is exact and cannot fail.
func NewTreasuryPolicy(cfg TreasuryConfig) *TreasuryPolicy {
	return &TreasuryPolicy{
		cfg:                  cfg,
		perPaymentCap:        moneyFromValidatedDollars(cfg.PerPaymentCap),
		hourlyTransferLimit:  moneyFromValidatedDollars(cfg.HourlyTransferLimit),
		dailyTransferLimit:   moneyFromValidatedDollars(cfg.DailyTransferLimit),
		minimumReserve:       moneyFromValidatedDollars(cfg.MinimumReserve),
		dailyInferenceBudget: moneyFromValidatedDollars(cfg.DailyInferenceBudget),
	}
}

// moneyFromValidatedDollars converts a dollar amount the caller has already
// validated (finite via ValidateTreasuryConfig) into Money. It rounds to the
// nearest cent, matching MoneyFromDollars.
func moneyFromValidatedDollars(dollars float64) Money {
	return MoneyFromCents(int64(math.Round(dollars * 100.0)))
}

// CheckPerPayment validates a single payment amount against the per-payment cap.
func (p *TreasuryPolicy) CheckPerPayment(amount Money) error {
	if !p.perPaymentCap.IsZero() && p.perPaymentCap.LessThan(amount) {
		return fmt.Errorf("treasury: payment %s exceeds cap %s", amount, p.perPaymentCap)
	}
	return nil
}

// CheckHourlyLimit validates a new payment against the hourly transfer budget,
// given the total already spent in the trailing hour.
func (p *TreasuryPolicy) CheckHourlyLimit(recentTotal, newAmount Money) error {
	if !p.hourlyTransferLimit.IsZero() && p.hourlyTransferLimit.LessThan(recentTotal.Add(newAmount)) {
		return fmt.Errorf("treasury: hourly limit %s would be exceeded", p.hourlyTransferLimit)
	}
	return nil
}

// CheckDailyLimit validates a new payment against the daily transfer budget,
// given the total already spent in the trailing day.
func (p *TreasuryPolicy) CheckDailyLimit(recentTotal, newAmount Money) error {
	if !p.dailyTransferLimit.IsZero() && p.dailyTransferLimit.LessThan(recentTotal.Add(newAmount)) {
		return fmt.Errorf("treasury: daily limit %s would be exceeded", p.dailyTransferLimit)
	}
	return nil
}

// CheckMinimumReserve validates that the post-payment balance stays at or above
// the reserve floor.
func (p *TreasuryPolicy) CheckMinimumReserve(balance Money) error {
	if !p.minimumReserve.IsZero() && balance.LessThan(p.minimumReserve) {
		return fmt.Errorf("treasury: balance %s below reserve %s", balance, p.minimumReserve)
	}
	return nil
}

// CheckInferenceBudget validates that daily LLM inference spend is within budget.
//
// This is the TREASURY's view of the cap, used when reasoning about wallet policy as a whole. It
// is NOT the enforcement path: enforcement lives at llm.Service.checkInferenceBudget, where every
// completion in the process passes through a single sink. Siting it there rather than here is
// deliberate -- the treasury does not see inference calls, and a spend guard installed somewhere
// the spending does not happen is the defect this whole change was fixing.
//
// Kept because the treasury policy is asked about its own limits (validation, config explain, the
// x402 gate's sibling checks) and answering "what is the inference cap" from the policy that owns
// every other cap is correct. The two agree by construction: both read the same configured value.
func (p *TreasuryPolicy) CheckInferenceBudget(dailySpend Money) error {
	if !p.dailyInferenceBudget.IsZero() && p.dailyInferenceBudget.LessThan(dailySpend) {
		return fmt.Errorf("treasury: daily inference spend %s exceeds budget %s", dailySpend, p.dailyInferenceBudget)
	}
	return nil
}

// Config returns the treasury configuration.
func (p *TreasuryPolicy) Config() TreasuryConfig { return p.cfg }
