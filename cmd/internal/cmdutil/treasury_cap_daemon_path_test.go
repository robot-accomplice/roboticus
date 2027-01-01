package cmdutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
)

// `roboticus serve` loads config through LoadConfig here, NOT through core's parser, so it
// needs the same post-parse heal. It did not have it.
//
// `roboticus config init` writes ONLY the alias names (daily_cap / transfer_limit). Unhealed,
// those stay inert and the ENFORCED fields keep their defaults -- $2000/day and $500/hour
// -- so an operator who accepted the generated config and set $5/$1 had 400x and 500x
// those limits applied to irreversible, signed on-chain authorizations, while `wallet
// show` printed the inert alias back as confirmation.
//
// core's own treasury_cap_alias_test.go covers the parser path, which was never broken.
// This asserts through the path the daemon actually takes.
func TestDaemonConfigLoadHealsTreasuryCapAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	// Only the aliases, exactly as `roboticus config init` writes them.
	if err := os.WriteFile(path, []byte("[treasury]\ndaily_cap = 5.0\ntransfer_limit = 1.0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigFile(path)
	if err := viper.ReadInConfig(); err != nil {
		t.Fatalf("read config: %v", err)
	}

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	if cfg.Treasury.DailyTransferLimit != 5.0 {
		t.Fatalf("enforced daily limit = %v, want 5.0 from daily_cap; the operator's cap is not the cap in force", cfg.Treasury.DailyTransferLimit)
	}
	if cfg.Treasury.HourlyTransferLimit != 1.0 {
		t.Fatalf("enforced hourly limit = %v, want 1.0 from transfer_limit", cfg.Treasury.HourlyTransferLimit)
	}
}
