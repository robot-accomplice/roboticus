// Code organization: part of package core, split from config_validation.go
// (~500-line cap). Holds the financial/wallet config validators (treasury, yield,
// revenue), wired into Config.Validate() alongside the other validators.
package core

import (
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"
)

func (c *Config) validateTreasury() error {
	if c.Treasury.DailyCap < 0 {
		return fmt.Errorf("%w: treasury.daily_cap must be >= 0, got %.2f", ErrConfig, c.Treasury.DailyCap)
	}
	if c.Treasury.PerPaymentCap <= 0 {
		return fmt.Errorf("%w: treasury.per_payment_cap must be > 0", ErrConfig)
	}
	if c.Treasury.TransferLimit < 0 {
		return fmt.Errorf("%w: treasury.transfer_limit must be >= 0, got %.2f", ErrConfig, c.Treasury.TransferLimit)
	}
	if c.Treasury.MinimumReserve < 0 {
		return fmt.Errorf("%w: treasury.minimum_reserve must be >= 0", ErrConfig)
	}
	return nil
}

// validateYield checks the yield protocol/chain name an IMPLEMENTED value. Empty
// is allowed (resolves to the DefaultConfig value, aave/base). Settable values
// come from the single sources ValidYieldProtocols()/ValidYieldChains(), which are
// scoped to what internal/wallet/yield.go actually implements; offering an
// unimplemented protocol/chain would be non-functional config (Rule 16). The same
// sets are offered by the UI (configstate knownEnums) and guarded by the config
// enum coherency test.
func (c *Config) validateYield() error {
	if c.Yield.Protocol != "" && !ValidYieldProtocol(c.Yield.Protocol) {
		return fmt.Errorf("%w: yield.protocol must be one of %s (only these are implemented); got %q",
			ErrConfig, strings.Join(ValidYieldProtocols(), ", "), c.Yield.Protocol)
	}
	if c.Yield.Chain != "" && !ValidYieldChain(c.Yield.Chain) {
		return fmt.Errorf("%w: yield.chain must be one of %s (only these are implemented); got %q",
			ErrConfig, strings.Join(ValidYieldChains(), ", "), c.Yield.Chain)
	}
	return nil
}

func (c *Config) validateRevenue() error {
	if c.Revenue.Enabled {
		if c.Revenue.TaxRate < 0 || c.Revenue.TaxRate > 1 {
			return fmt.Errorf("%w: revenue.tax_rate must be in [0,1], got %f", ErrConfig, c.Revenue.TaxRate)
		}
		if c.Revenue.DestinationWallet == "" {
			return fmt.Errorf("%w: revenue.destination_wallet is required when revenue is enabled", ErrConfig)
		}
	}
	return nil
}

// educateRetentionWindows warns when a compliance-governed retention window is set below its
// advisory floor. It NEVER clamps and never errors: how long the books, the authority trail, and
// the security forensics are kept is the user's compliance decision, not the framework's. Our job
// is to make sure they know the consequence, then honor the choice.
//
// Only 0 falls back to the class default (the config-wide 0=auto convention), so an unset knob
// cannot be read as "delete immediately" while an explicit short window is still respected.
func (c *Config) educateRetentionWindows() {
	for _, w := range []struct {
		days  int
		floor int
		knob  string
		cost  string
	}{
		{c.Retention.FinancialDays, FinancialRetentionAdvisoryFloorDays, "retention.financial_days",
			"transactions, x402 payments and per-inference spend are deleted this early; accounting and tax records commonly must survive several years"},
		{c.Retention.AuditDays, AuditRetentionAdvisoryFloorDays, "retention.audit_days",
			"the authority trail (RBAC, policy, consent, approvals, and the Rule 14 record of autonomous decisions) is deleted this early, shrinking what can be reconstructed about what the agent did on its own authority"},
		{c.Retention.SecurityDays, SecurityRetentionAdvisoryFloorDays, "retention.security_days",
			"abuse/security forensics are deleted this early, shortening the window in which an incident can still be investigated"},
	} {
		if w.days > 0 && w.days < w.floor {
			log.Warn().
				Int("configured_days", w.days).
				Int("advisory_floor_days", w.floor).
				Str("knob", w.knob).
				Msgf("%s is below the advisory floor: %s. Honoring your setting — this is your compliance call, not the framework's.", w.knob, w.cost)
		}
	}
}
