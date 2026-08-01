package core

import (
	"os"
	"path/filepath"
	"testing"
)

// The caps an operator SETS must be the caps the daemon ENFORCES.
//
// `roboticus config init` writes exactly three treasury keys -- daily_cap, per_payment_cap,
// transfer_limit (cmd/configcmd/init_cmd.go). Only per_payment_cap was enforced. The x402
// gate reads HourlyTransferLimit/DailyTransferLimit, and because the parser overlays the file
// onto DefaultConfig(), the two keys the template never writes kept their defaults: $500/hour
// and $2000/day.
//
// So an operator accepting the generated config believed autonomous spend was capped at
// $1/transfer and $5/day while the daemon enforced $500/hour and $2000/day -- a 500x/400x gap
// on irreversible, signed on-chain authorizations. `wallet show` then printed "Daily budget"
// from the inert alias, confirming the phantom cap back to them.
//
// config_types.go declares DailyCap as a "Go alias mirroring `daily_transfer_limit`". The
// alias was declared; the mirroring was never implemented. Found by the v1.7.0 ABORT
// premortem; previously recorded unremediated as G086.
func TestTreasuryAliasCapsAreEnforced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	// Exactly what `config init` writes, and nothing else.
	content := "agent.id = \"t\"\nagent.name = \"t\"\n\n" +
		"[treasury]\ndaily_cap = 5.0\nper_payment_cap = 1.0\ntransfer_limit = 1.0\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if cfg.Treasury.DailyTransferLimit != 5.0 {
		t.Errorf("BLOCKER (fund-safety): operator set daily_cap=5.00 but the ENFORCED "+
			"daily_transfer_limit is %.2f — autonomous spend is %.0fx looser than configured",
			cfg.Treasury.DailyTransferLimit, cfg.Treasury.DailyTransferLimit/5.0)
	}
	if cfg.Treasury.HourlyTransferLimit != 1.0 {
		t.Errorf("BLOCKER (fund-safety): operator set transfer_limit=1.00 but the ENFORCED "+
			"hourly_transfer_limit is %.2f", cfg.Treasury.HourlyTransferLimit)
	}
}

// The mirror must never LOOSEN a cap. When both the alias and the enforced key are set and
// they disagree, the more restrictive wins: a spend cap is a ceiling, and resolving a
// disagreement upward would let a stale alias raise a limit the operator lowered.
func TestTreasuryAliasNeverLoosensACap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	content := "agent.id = \"t\"\nagent.name = \"t\"\n\n[treasury]\n" +
		"daily_cap = 900.0\ndaily_transfer_limit = 10.0\n" +
		"transfer_limit = 900.0\nhourly_transfer_limit = 3.0\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Treasury.DailyTransferLimit != 10.0 {
		t.Errorf("a disagreeing alias loosened the daily cap to %.2f (tighter value was 10.00)",
			cfg.Treasury.DailyTransferLimit)
	}
	if cfg.Treasury.HourlyTransferLimit != 3.0 {
		t.Errorf("a disagreeing alias loosened the hourly cap to %.2f (tighter value was 3.00)",
			cfg.Treasury.HourlyTransferLimit)
	}
}
