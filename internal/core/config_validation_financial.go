// Code organization: part of package core, split from config_validation.go
// (~500-line cap). Holds the financial/wallet config validators (treasury, yield,
// revenue), wired into Config.Validate() alongside the other validators.
package core

import (
	"fmt"
	"strings"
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
