package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/testutil"
)

// invalidSecurityTOML is a persisted config with one invalid ceiling and one
// invalid authority — the same two repairs the core config detector surfaces.
const invalidSecurityTOML = `
[security]
threat_caution_ceiling = "medium"
allowlist_authority = "None"
`

// writeTempConfig writes raw TOML to a disposable file under t.TempDir so the
// shell only ever touches a throwaway config, never ~/.roboticus[-dev].
func writeTempConfig(t *testing.T, toml string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

func findDomain(rep MechanicReport, name string) (DomainReport, bool) {
	for _, d := range rep.Domains {
		if d.Domain == name {
			return d, true
		}
	}
	return DomainReport{}, false
}

// TestRunMechanic_ReportMode_DatabaseAppliesConfigProposes proves the core
// risk-tiered contract: in report mode (Apply=false) the auto-tier DATABASE
// domain still runs and auto-applies, while the propose-tier CONFIG domain only
// proposes — a seeded invalid config shows up in Proposed and the TOML is left
// byte-for-byte unchanged. This is the heartbeat-equivalent posture and the
// whole reason the shell exists: low-risk heals run, sensitive heals wait for
// confirmation.
func TestRunMechanic_ReportMode_DatabaseAppliesConfigProposes(t *testing.T) {
	store := testutil.TempStore(t)
	path := writeTempConfig(t, invalidSecurityTOML)
	before, _ := os.ReadFile(path)

	rep, err := RunMechanic(context.Background(), Deps{
		Store:                   store,
		ConfigPath:              path,
		QuarantineRetentionDays: 30,
	}, Options{Apply: false})
	if err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}

	db, ok := findDomain(rep, "database")
	if !ok {
		t.Fatalf("database domain missing: %+v", rep.Domains)
	}
	if db.Tier != TierAutoApply {
		t.Fatalf("database domain must be auto-apply tier; got %v", db.Tier)
	}
	if db.Err != nil {
		t.Fatalf("database domain errored: %v", db.Err)
	}
	if len(db.Applied) == 0 {
		t.Fatalf("database domain must auto-apply even in report mode; got no Applied actions")
	}
	dbReport, isReport := db.Detail.(RepairReport)
	if !isReport {
		t.Fatalf("database domain Detail must be RepairReport; got %T", db.Detail)
	}
	if !strings.EqualFold(dbReport.IntegrityRecheck, "ok") {
		t.Fatalf("expected integrity recheck ok; got %q", dbReport.IntegrityRecheck)
	}

	cfg, ok := findDomain(rep, "config")
	if !ok {
		t.Fatalf("config domain missing: %+v", rep.Domains)
	}
	if cfg.Tier != TierProposeOnly {
		t.Fatalf("config domain must be propose-only tier; got %v", cfg.Tier)
	}
	if len(cfg.Applied) != 0 {
		t.Fatalf("config domain must NOT auto-apply in report mode; got Applied=%+v", cfg.Applied)
	}
	if len(cfg.Proposed) != 2 {
		t.Fatalf("expected 2 proposed config repairs; got %+v", cfg.Proposed)
	}

	// Aggregate accessors must reflect the same split.
	if len(rep.AutoApplied()) == 0 {
		t.Fatalf("AutoApplied() must include database actions")
	}
	if len(rep.Proposed()) != 2 {
		t.Fatalf("Proposed() must surface the 2 config repairs; got %+v", rep.Proposed())
	}

	// Tier safety: report mode must not have touched the config file.
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatalf("report mode mutated the config file (propose-tier auto-applied)")
	}
}

// TestRunMechanic_ApplyConfirmed_WritesConfig proves that when the operator has
// confirmed, the propose-tier config domain applies: the invalid TOML is healed
// and the applied actions are reported. This is the only path that may rewrite a
// sensitive domain.
func TestRunMechanic_ApplyConfirmed_WritesConfig(t *testing.T) {
	store := testutil.TempStore(t)
	path := writeTempConfig(t, invalidSecurityTOML)

	rep, err := RunMechanic(context.Background(), Deps{
		Store:      store,
		ConfigPath: path,
	}, Options{Domains: []string{"config"}, Apply: true, Confirmed: true})
	if err != nil {
		t.Fatalf("RunMechanic(apply config): %v", err)
	}

	cfg, ok := findDomain(rep, "config")
	if !ok {
		t.Fatalf("config domain missing: %+v", rep.Domains)
	}
	if len(cfg.Applied) != 2 {
		t.Fatalf("expected 2 applied config repairs; got %+v", cfg.Applied)
	}
	// Each applied action must carry a reversal note (Rule 14).
	for _, a := range cfg.Applied {
		if strings.TrimSpace(a.Reversal) == "" {
			t.Fatalf("applied config action missing reversal note: %+v", a)
		}
	}

	// The on-disk config must now validate and have no remaining repairs.
	remaining, err := core.ProposedConfigRepairs(path)
	if err != nil {
		t.Fatalf("ProposedConfigRepairs after apply: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected no remaining repairs after confirmed apply; got %+v", remaining)
	}
}

// TestRunMechanic_SingleDomainFilter proves Domains=["config"] runs ONLY the
// config domain — the database domain is not present in the report.
func TestRunMechanic_SingleDomainFilter(t *testing.T) {
	store := testutil.TempStore(t)
	path := writeTempConfig(t, invalidSecurityTOML)

	rep, err := RunMechanic(context.Background(), Deps{
		Store:      store,
		ConfigPath: path,
	}, Options{Domains: []string{"config"}, Apply: false})
	if err != nil {
		t.Fatalf("RunMechanic(filter): %v", err)
	}
	if len(rep.Domains) != 1 {
		t.Fatalf("expected exactly 1 domain in report; got %+v", rep.Domains)
	}
	if _, ok := findDomain(rep, "config"); !ok {
		t.Fatalf("config domain must be present under the filter")
	}
	if _, ok := findDomain(rep, "database"); ok {
		t.Fatalf("database domain must be excluded by the filter")
	}
}

// TestRunMechanic_DatabaseDomainMatchesRunDatabaseRepair proves the database
// domain produces the same RepairReport content as calling RunDatabaseRepair
// directly — behavior preservation (the shell only wraps, it does not change the
// repair).
func TestRunMechanic_DatabaseDomainMatchesRunDatabaseRepair(t *testing.T) {
	store := testutil.TempStore(t)

	direct, err := RunDatabaseRepair(context.Background(), store, RepairOptions{
		Prune:                   true,
		FullVacuum:              false,
		QuarantineRetentionDays: 0,
	})
	if err != nil {
		t.Fatalf("RunDatabaseRepair: %v", err)
	}

	rep, err := RunMechanic(context.Background(), Deps{Store: store}, Options{
		Domains: []string{"database"}, Apply: false,
	})
	if err != nil {
		t.Fatalf("RunMechanic(database): %v", err)
	}
	db, ok := findDomain(rep, "database")
	if !ok {
		t.Fatalf("database domain missing")
	}
	got, isReport := db.Detail.(RepairReport)
	if !isReport {
		t.Fatalf("database domain Detail must be RepairReport; got %T", db.Detail)
	}
	if !strings.EqualFold(got.IntegrityRecheck, direct.IntegrityRecheck) {
		t.Fatalf("integrity mismatch: shell=%q direct=%q", got.IntegrityRecheck, direct.IntegrityRecheck)
	}
	if got.Maintenance.Healthy != direct.Maintenance.Healthy {
		t.Fatalf("maintenance.Healthy mismatch: shell=%v direct=%v", got.Maintenance.Healthy, direct.Maintenance.Healthy)
	}
}

// TestRunMechanic_ProposeTierNeverAppliedWithoutConfirm proves the tier-safety
// invariant from every angle: a propose-tier domain is NEVER applied unless BOTH
// Apply AND Confirmed are set. Apply-without-confirm and confirm-without-apply
// both leave the config untouched.
func TestRunMechanic_ProposeTierNeverAppliedWithoutConfirm(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{"report-mode", Options{Apply: false, Confirmed: false}},
		{"apply-without-confirm", Options{Apply: true, Confirmed: false}},
		{"confirm-without-apply", Options{Apply: false, Confirmed: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testutil.TempStore(t)
			path := writeTempConfig(t, invalidSecurityTOML)
			before, _ := os.ReadFile(path)

			rep, err := RunMechanic(context.Background(), Deps{
				Store:      store,
				ConfigPath: path,
			}, mergeDomains(tc.opts, []string{"config"}))
			if err != nil {
				t.Fatalf("RunMechanic: %v", err)
			}
			cfg, _ := findDomain(rep, "config")
			if len(cfg.Applied) != 0 {
				t.Fatalf("propose-tier domain applied without (Apply && Confirmed): %+v", cfg.Applied)
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatalf("propose-tier domain mutated config without confirmation")
			}
		})
	}
}

func mergeDomains(o Options, domains []string) Options {
	o.Domains = domains
	return o
}
