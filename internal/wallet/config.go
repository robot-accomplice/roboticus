package wallet

// config.go — wallet OWNS its own configuration.
//
// This struct lived in internal/core, which made the god package own every domain's config and forced anyone wanting these settings to depend on core. core.Config now COMPOSES this type, so the dependency points into the domain rather than out of it. Callers are unaffected: they reach these through field access on the composed config, never by naming the type.

// Config holds crypto wallet settings.
type Config struct {
	Path               string `json:"path" toml:"path" mapstructure:"path"`
	ChainID            uint64 `json:"chain_id" toml:"chain_id" mapstructure:"chain_id"`
	RPCURL             string `json:"rpc_url" toml:"rpc_url" mapstructure:"rpc_url"`
	BalancePollSeconds int    `json:"balance_poll_seconds" toml:"balance_poll_seconds" mapstructure:"balance_poll_seconds"` // 0 = disabled, default 60
	// USDCAddress is the USDC ERC-20 contract for this chain, used by the x402
	// autonomous-payment minimum-reserve gate to read the spendable balance. When
	// empty, the reserve gate is disabled (per-payment + hourly/daily still
	// enforce) and the daemon warns at activation.
	USDCAddress string `json:"usdc_address,omitempty" toml:"usdc_address" mapstructure:"usdc_address"`
}

