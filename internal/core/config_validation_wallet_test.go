package core

import (
	"strings"
	"testing"
)

// TestConfig_Validate_Wallet asserts the wallet RPC URL is validated. This matters
// because the dashboard config patch can now write wallet.rpc_url to disk, after
// which it is used to construct the chain client — so a non-RPC scheme (file://,
// javascript:, bare value) must be rejected, while real RPC URLs and an empty
// value (wallet disabled) pass.
func TestConfig_Validate_Wallet(t *testing.T) {
	tests := []struct {
		name        string
		rpc         string
		errContains string // "" means must pass
	}{
		{"https RPC passes", "https://mainnet.base.org", ""},
		{"http RPC passes", "http://localhost:8545", ""},
		{"wss RPC passes", "wss://base.example/ws", ""},
		{"empty disabled passes", "", ""},
		{"file scheme rejected", "file:///etc/passwd", "must use http(s) or ws(s)"},
		{"javascript scheme rejected", "javascript:alert(1)", "must use http(s) or ws(s)"},
		{"bare value rejected (no host)", "mainnet.base.org", "must use http(s) or ws(s)"},
		{"scheme without host rejected", "https://", "must include a host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Wallet.RPCURL = tt.rpc
			err := cfg.Validate()
			if tt.errContains == "" {
				if err != nil {
					t.Fatalf("expected pass, got: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.errContains) {
				t.Fatalf("expected error containing %q, got: %v", tt.errContains, err)
			}
		})
	}
}

// TestConfig_Validate_Yield asserts the yield protocol/chain validator accepts
// only IMPLEMENTED values (aave/base, internal/wallet/yield.go) and rejects the
// previously-offered but non-functional ones (compound/ethereum/polygon) and
// typos, with a clear message. Empty is allowed (resolves to the default).
func TestConfig_Validate_Yield(t *testing.T) {
	t.Run("implemented values pass", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Protocol = "aave"
		cfg.Yield.Chain = "base"
		if err := cfg.Validate(); err != nil {
			t.Fatalf("aave/base should pass, got: %v", err)
		}
	})
	t.Run("empty allowed", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Protocol = ""
		cfg.Yield.Chain = ""
		if err := cfg.Validate(); err != nil {
			t.Fatalf("empty yield protocol/chain should pass, got: %v", err)
		}
	})
	t.Run("unimplemented protocol rejected", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Protocol = "compound"
		err := cfg.Validate()
		if err == nil {
			t.Fatal("unimplemented protocol 'compound' must be rejected (non-functional config), got nil")
		}
		if !strings.Contains(err.Error(), "yield.protocol") {
			t.Fatalf("error should name yield.protocol; got: %v", err)
		}
	})
	t.Run("unimplemented chain rejected", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Chain = "ethereum"
		err := cfg.Validate()
		if err == nil {
			t.Fatal("unimplemented chain 'ethereum' must be rejected (non-functional config), got nil")
		}
		if !strings.Contains(err.Error(), "yield.chain") {
			t.Fatalf("error should name yield.chain; got: %v", err)
		}
	})
}

func TestConfig_Validate_TreasuryLimitsPositive(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(*Config)
		errContains string
	}{
		{
			"negative daily_cap",
			func(c *Config) { c.Treasury.DailyCap = -1.0 },
			"daily_cap must be >= 0",
		},
		{
			"negative per_payment_cap",
			func(c *Config) { c.Treasury.PerPaymentCap = -0.01 },
			"per_payment_cap must be > 0",
		},
		{
			"negative transfer_limit",
			func(c *Config) { c.Treasury.TransferLimit = -5.0 },
			"transfer_limit must be >= 0",
		},
		{
			"negative minimum_reserve",
			func(c *Config) { c.Treasury.MinimumReserve = -100.0 },
			"minimum_reserve must be >= 0",
		},
		{
			"zero values are fine",
			func(c *Config) {
				c.Treasury.DailyCap = 0
				c.Treasury.TransferLimit = 0
			},
			"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.mutate(&cfg)
			err := cfg.Validate()
			if tt.errContains == "" {
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("expected error containing %q, got: %v", tt.errContains, err)
			}
		})
	}
}
