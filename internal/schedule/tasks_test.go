package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/testutil"
)

type stubDB struct {
	execQuery string
	execArgs  []any
	execErr   error
	execCount int
	queries   []string
}

func (s *stubDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.execCount++
	s.execQuery = query
	s.execArgs = args
	s.queries = append(s.queries, query)
	return stubResult(1), s.execErr
}

func (s *stubDB) QueryRowContext(_ context.Context, _ string, _ ...any) *sql.Row {
	return &sql.Row{}
}

type stubResult int64

type stubMaintenanceDB struct {
	healthy       bool
	quickCheck    []string
	checkErr      error
	backupPath    string
	backupErr     error
	checkCount    int
	backupCount   int
	lastBackupDir string
}

func (s *stubMaintenanceDB) CheckDatabaseIntegrity(_ context.Context) (bool, []string, error) {
	s.checkCount++
	if s.quickCheck == nil {
		s.quickCheck = []string{"ok"}
	}
	return s.healthy, s.quickCheck, s.checkErr
}

func (s *stubMaintenanceDB) CreateVerifiedDatabaseBackup(_ context.Context, dir string, _ int, _ int, _ string) (string, error) {
	s.backupCount++
	s.lastBackupDir = dir
	return s.backupPath, s.backupErr
}

func (r stubResult) LastInsertId() (int64, error) { return int64(r), nil }
func (r stubResult) RowsAffected() (int64, error) { return int64(r), nil }

func TestMemoryLoopTask_Run_UsesConsolidationFunc(t *testing.T) {
	called := false
	task := &MemoryLoopTask{
		Consolidate: func(ctx context.Context, force bool) string {
			called = true
			if force {
				t.Fatal("force should be false on heartbeat consolidation")
			}
			return "indexed=1 deduped=2 promoted=3 pruned=4"
		},
	}

	result := task.Run(context.Background(), &TickContext{})
	if !called {
		t.Fatal("consolidation function was not called")
	}
	if !result.Success {
		t.Fatal("task should succeed")
	}
	if result.Message != "indexed=1 deduped=2 promoted=3 pruned=4" {
		t.Fatalf("message = %q", result.Message)
	}
}

func TestMetricSnapshotTask_Run_WritesCurrentSchema(t *testing.T) {
	store := &stubDB{}
	task := &MetricSnapshotTask{Store: store}
	tctx := &TickContext{
		CreditBalance: 12.5,
		USDCBalance:   42.75,
		SurvivalTier:  core.SurvivalTierStable,
		Timestamp:     time.Date(2026, 4, 17, 10, 30, 0, 0, time.UTC),
	}

	result := task.Run(context.Background(), tctx)
	if !result.Success {
		t.Fatalf("task should succeed: %+v", result)
	}
	if store.execQuery == "" {
		t.Fatal("expected insert query to run")
	}
	if want := "INSERT INTO metric_snapshots (id, metrics_json, alerts_json)"; store.execQuery[:len(want)] != want {
		t.Fatalf("query = %q", store.execQuery)
	}
	if len(store.execArgs) != 1 {
		t.Fatalf("arg count = %d, want 1", len(store.execArgs))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(store.execArgs[0].(string)), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["survival_tier"] != "stable" {
		t.Fatalf("survival_tier = %v", payload["survival_tier"])
	}
	if payload["timestamp"] != "2026-04-17T10:30:00Z" {
		t.Fatalf("timestamp = %v", payload["timestamp"])
	}
}

func TestMaintenanceLoopTask_Run_ExecutesCleanupQueries(t *testing.T) {
	store := &stubDB{}
	task := &MaintenanceLoopTask{Store: store}

	result := task.Run(context.Background(), &TickContext{})
	if !result.Success {
		t.Fatalf("task should succeed: %+v", result)
	}
	if store.execCount != 1 {
		t.Fatalf("exec count = %d, want 1", store.execCount)
	}
	if len(store.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(store.queries))
	}
	if !strings.Contains(store.queries[0], "UPDATE cron_jobs SET lease_holder = NULL") {
		t.Fatalf("query should clear expired leases, got %q", store.queries[0])
	}
	if !strings.HasPrefix(result.Message, "leases_cleared=1") {
		t.Fatalf("message = %q", result.Message)
	}
	// Every completing tick now records its wall-clock cost (Rule 14).
	if !strings.Contains(result.Message, "elapsed=") {
		t.Fatalf("message must record elapsed, got %q", result.Message)
	}
}

// A maintenance tick that outlasts its OverrunBudget must ALARM (Rule 14) — a pass
// contending with live turns is a real degradation, not a silent slowdown. The injectable
// clock makes the elapsed deterministic. maintenanceOverrunAlarm is the pure threshold.
func TestMaintenanceLoopTask_OverrunAlarm(t *testing.T) {
	// Pure helper: below/at budget is quiet; above alarms.
	if _, over := maintenanceOverrunAlarm(30*time.Second, time.Minute); over {
		t.Fatal("under budget must not alarm")
	}
	if _, over := maintenanceOverrunAlarm(2*time.Minute, time.Minute); !over {
		t.Fatal("over budget must alarm")
	}
	if _, over := maintenanceOverrunAlarm(2*time.Minute, 0); over {
		t.Fatal("a zero budget disables the alarm")
	}

	// Integration: a tick whose clock advances past the budget surfaces overrun= in the message.
	base := time.Unix(1_700_000_000, 0)
	calls := 0
	store := &stubDB{}
	task := &MaintenanceLoopTask{
		Store:         store,
		OverrunBudget: time.Minute,
		Now: func() time.Time {
			calls++
			if calls == 1 {
				return base // start
			}
			return base.Add(2 * time.Minute) // end: overran the 1m budget
		},
	}
	result := task.Run(context.Background(), &TickContext{})
	if !result.Success {
		t.Fatalf("task should still succeed on overrun: %+v", result)
	}
	if !strings.Contains(result.Message, "overrun=") {
		t.Fatalf("overrunning tick must surface overrun= in the message, got %q", result.Message)
	}
}

// The maintenance heartbeat measured its interval from last-STARTED, so when a run
// OVERRAN its interval (the judge flood: N files x ~6-7s >> the 60s interval) the next
// tick re-fired immediately -> back-to-back runs, no recovery gap, amplifying the storm.
// The completion-gate stamps the interval clock AFTER the work finishes, so an
// overrunning run still yields a full inter-run gap. This test fails against the old
// stamp-at-start code (shouldRunHygiene would be true immediately after the overrun).
func TestMaintenanceLoopTask_Run_HygieneCompletionGate(t *testing.T) {
	store := &stubDB{}
	hygieneRuns := 0
	task := &MaintenanceLoopTask{
		Store:           store,
		HygieneInterval: 40 * time.Millisecond,
		Hygiene: func(context.Context) (string, error) {
			hygieneRuns++
			time.Sleep(80 * time.Millisecond) // OVERRUN: hygiene takes 2x its interval
			return "cleaned", nil
		},
	}

	task.Run(context.Background(), &TickContext{})
	if hygieneRuns != 1 {
		t.Fatalf("hygiene should run once on the first tick, got %d", hygieneRuns)
	}
	// Immediately after an overrunning run, the completion-gate must impose a gap.
	if task.shouldRunHygiene() {
		t.Fatal("completion-gate failed: hygiene is due again immediately after an overrun (stamp-at-start bug)")
	}
	task.Run(context.Background(), &TickContext{})
	if hygieneRuns != 1 {
		t.Fatalf("hygiene must NOT re-run back-to-back after an overrun; ran %d times", hygieneRuns)
	}
	// A full interval AFTER completion, it is due again.
	time.Sleep(45 * time.Millisecond)
	if !task.shouldRunHygiene() {
		t.Fatal("hygiene should be due again a full interval after completion")
	}
}

// TestMaintenanceLoopTask_Run_ReportsConfigRepairsAvailableWithoutWriting proves
// the heartbeat surfaces available config repairs (via the real single-source
// core detector against a throwaway temp config) and does NOT rewrite the file.
// Prompt-first is mandatory: the heartbeat reports, it never auto-heals the TOML.
func TestMaintenanceLoopTask_Run_ReportsConfigRepairsAvailableWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	cfgPath := dir + "/roboticus.toml"
	original := "[security]\nthreat_caution_ceiling = \"medium\"\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	store := &stubDB{}
	task := &MaintenanceLoopTask{
		Store: store,
		ConfigRepairsReport: func(ctx context.Context) string {
			repairs, err := core.ProposedConfigRepairs(cfgPath)
			if err != nil || len(repairs) == 0 {
				return ""
			}
			return "1"
		},
	}

	result := task.Run(context.Background(), &TickContext{})
	if !result.Success {
		t.Fatalf("task should succeed: %+v", result)
	}
	if !strings.Contains(result.Message, "config_repairs_available=1") {
		t.Fatalf("expected config_repairs_available in message; got %q", result.Message)
	}

	// Report-only: the temp config must be byte-for-byte unchanged.
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("re-read config: %v", err)
	}
	if string(after) != original {
		t.Fatalf("heartbeat rewrote the config (must be report-only); got:\n%s", after)
	}
}

func TestMaintenanceLoopTask_Run_DatabaseIntegrityAndBackup(t *testing.T) {
	store := &stubDB{}
	maintenance := &stubMaintenanceDB{healthy: true, backupPath: "/tmp/state.db.backup.db"}
	task := &MaintenanceLoopTask{
		Store:             store,
		Database:          maintenance,
		BackupsEnabled:    true,
		BackupDir:         "/tmp/db-backups",
		BackupRetention:   30,
		BackupMaxCount:    2,
		BackupInterval:    time.Hour,
		IntegrityInterval: time.Hour,
	}

	result := task.Run(context.Background(), &TickContext{})
	if !result.Success {
		t.Fatalf("task should succeed: %+v", result)
	}
	if maintenance.checkCount != 1 {
		t.Fatalf("check count = %d, want 1", maintenance.checkCount)
	}
	if maintenance.backupCount != 1 {
		t.Fatalf("backup count = %d, want 1", maintenance.backupCount)
	}
	if maintenance.lastBackupDir != "/tmp/db-backups" {
		t.Fatalf("backup dir = %q", maintenance.lastBackupDir)
	}
	if !strings.Contains(result.Message, "integrity=ok") || !strings.Contains(result.Message, "backup=/tmp/state.db.backup.db") {
		t.Fatalf("message missing database maintenance evidence: %q", result.Message)
	}
}

func TestMaintenanceLoopTask_Run_FailsOnUnhealthyDatabase(t *testing.T) {
	store := &stubDB{}
	maintenance := &stubMaintenanceDB{healthy: false, quickCheck: []string{"bad page"}}
	task := &MaintenanceLoopTask{
		Store:             store,
		Database:          maintenance,
		IntegrityInterval: time.Hour,
	}

	result := task.Run(context.Background(), &TickContext{})
	if result.Success {
		t.Fatalf("task should fail on unhealthy database: %+v", result)
	}
	if !strings.Contains(result.Message, "database quick_check failed") {
		t.Fatalf("message = %q", result.Message)
	}
}

func TestMaintenanceLoopTask_Run_RepairsDerivedDatabaseDamage(t *testing.T) {
	store := &stubDB{}
	maintenance := &stubMaintenanceDB{healthy: false, quickCheck: []string{`fts5: corruption found reading blob 1924145348609 from table "memory_fts"`}}
	repairCalled := false
	task := &MaintenanceLoopTask{
		Store:             store,
		Database:          maintenance,
		IntegrityInterval: time.Hour,
		RepairDerived: func(ctx context.Context, repair bool) (string, string, error) {
			repairCalled = true
			if !repair {
				t.Fatal("maintenance heartbeat must request repair, not only assessment")
			}
			return "repaired", "rebuilt repairable derived structures: memory_fts_data", nil
		},
	}

	result := task.Run(context.Background(), &TickContext{})
	if !repairCalled {
		t.Fatal("derived repair callback was not called")
	}
	if !result.Success {
		t.Fatalf("repairable derived damage should be repaired without failing heartbeat: %+v", result)
	}
	if !strings.Contains(result.Message, "integrity=repaired") {
		t.Fatalf("message missing repair evidence: %q", result.Message)
	}
}

func TestMaintenanceLoopTask_Run_FailsWhenDerivedRepairNeedsManualAction(t *testing.T) {
	store := &stubDB{}
	maintenance := &stubMaintenanceDB{healthy: false, quickCheck: []string{"database disk image is malformed"}}
	task := &MaintenanceLoopTask{
		Store:             store,
		Database:          maintenance,
		IntegrityInterval: time.Hour,
		RepairDerived: func(ctx context.Context, repair bool) (string, string, error) {
			return "needs_manual_action", "quick_check failure involves authoritative or unknown structures: turns", nil
		},
	}

	result := task.Run(context.Background(), &TickContext{})
	if result.Success {
		t.Fatalf("manual-action corruption must fail heartbeat: %+v", result)
	}
	if !strings.Contains(result.Message, "derived repair status=needs_manual_action") {
		t.Fatalf("message missing repair status: %q", result.Message)
	}
}

func TestTreasuryLoopTask_Run_PersistsTreasuryState(t *testing.T) {
	store := testutil.TempStore(t)

	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO wallet_balances (symbol, name, balance, contract, decimals, is_native, updated_at)
		 VALUES ('USDC', 'USD Coin', 42.5, '', 6, 0, datetime('now')),
		        ('ETH', 'Ethereum', 1.5, '', 18, 1, datetime('now')),
		        ('aUSDC', 'Aave USDC', 7.25, '', 6, 0, datetime('now'))`); err != nil {
		t.Fatalf("seed balances: %v", err)
	}

	task := &TreasuryLoopTask{Store: store}
	tctx := &TickContext{SurvivalTier: core.SurvivalTierStable}
	result := task.Run(context.Background(), tctx)
	if !result.Success {
		t.Fatalf("task should succeed: %+v", result)
	}
	if tctx.USDCBalance != 42.5 {
		t.Fatalf("tick usdc balance = %v, want 42.5", tctx.USDCBalance)
	}

	var usdc, native, atoken float64
	var tier string
	if err := store.QueryRowContext(context.Background(),
		`SELECT usdc_balance, native_balance, atoken_balance, survival_tier FROM treasury_state WHERE id = 1`).Scan(&usdc, &native, &atoken, &tier); err != nil {
		t.Fatalf("query treasury_state: %v", err)
	}
	if usdc != 42.5 {
		t.Fatalf("usdc_balance = %v, want 42.5", usdc)
	}
	if native != 1.5 {
		t.Fatalf("native_balance = %v, want 1.5", native)
	}
	if atoken != 7.25 {
		t.Fatalf("atoken_balance = %v, want 7.25", atoken)
	}
	if tier != core.SurvivalTierStable.String() {
		t.Fatalf("survival_tier = %q", tier)
	}
}

func TestMaintenanceLoopTask_RunsHygieneOnInterval(t *testing.T) {
	store := &stubDB{}
	calls := 0
	task := &MaintenanceLoopTask{
		Store:           store,
		Hygiene:         func(ctx context.Context) (string, error) { calls++; return "churn_questions_removed=1", nil },
		HygieneInterval: time.Hour,
	}

	r1 := task.Run(context.Background(), &TickContext{})
	if calls != 1 {
		t.Fatalf("hygiene calls after first run = %d, want 1", calls)
	}
	if !strings.Contains(r1.Message, "hygiene=churn_questions_removed=1") {
		t.Fatalf("task message should carry the hygiene report, got %q", r1.Message)
	}

	// Second run inside the interval must not re-run hygiene.
	_ = task.Run(context.Background(), &TickContext{})
	if calls != 1 {
		t.Fatalf("hygiene must respect its interval, got %d calls", calls)
	}
}

func TestMaintenanceLoopTask_HygieneDisabledWithoutFunc(t *testing.T) {
	task := &MaintenanceLoopTask{Store: &stubDB{}, HygieneInterval: time.Hour}
	if task.shouldRunHygiene() {
		t.Fatal("hygiene must be disabled when no func is wired")
	}
}

// Every report hook has to actually reach the operator. Six of the seven had no test at all: a hook
// that is assigned but whose firing block never runs produces exactly the silence of a healthy
// instance, which is the same thing the operator sees when the domain is not wired at all (#349).
//
// This drives every hook at once and asserts each summary appears under its own label, so a hook
// whose firing block stops running fails here.
//
// Two things it deliberately does NOT claim to catch, verified by mutation rather than assumed:
// argument ORDER in the assembly is not load-bearing (each summary carries its own label, so a
// transposed pair still reads correctly), and a dropped format verb is caught earlier and harder by
// go vet's Printf arity check, which turns it into a build failure.
func TestMaintenanceLoopTask_Run_EveryReportHookReachesTheMessage(t *testing.T) {
	report := func(s string) func(context.Context) string {
		return func(context.Context) string { return s }
	}
	task := &MaintenanceLoopTask{
		Store:                   &stubDB{},
		ConfigRepairsReport:     report("cfg-probe"),
		WorkspaceDetritusReport: report("workspace-probe"),
		PluginsSkillsReport:     report("plugins-probe"),
		SecurityFindingsReport:  report("security-probe"),
		AutonomicReport:         report("autonomic-probe"),
		DiskReclaimReport:       report("disk-probe"),
		ScratchpadReport:        report("scratchpad-probe"),
	}

	result := task.Run(context.Background(), &TickContext{})
	if !result.Success {
		t.Fatalf("task should succeed: %+v", result)
	}
	for _, want := range []string{
		"config_repairs_available=cfg-probe",
		"workspace_detritus_available=workspace-probe",
		"plugins_skills_available=plugins-probe",
		"security_findings=security-probe",
		"autonomic_recommendation=autonomic-probe",
		"disk_reclaimable=disk-probe",
		"scratchpad_lifecycle=scratchpad-probe",
	} {
		if !strings.Contains(result.Message, want) {
			t.Errorf("maintenance message is missing %q; got %q", want, result.Message)
		}
	}
}

// A healthy instance must stay quiet. A hook returning "" has to contribute nothing, or the
// heartbeat line grows a label every tick regardless of state and the operator learns to skip it --
// at which point a real finding is invisible for a reason no code change will reveal.
func TestMaintenanceLoopTask_Run_SilentHooksAddNothing(t *testing.T) {
	silent := func(context.Context) string { return "" }
	task := &MaintenanceLoopTask{
		Store:                   &stubDB{},
		ConfigRepairsReport:     silent,
		WorkspaceDetritusReport: silent,
		PluginsSkillsReport:     silent,
		SecurityFindingsReport:  silent,
		AutonomicReport:         silent,
		DiskReclaimReport:       silent,
		ScratchpadReport:        silent,
	}

	result := task.Run(context.Background(), &TickContext{})
	if !result.Success {
		t.Fatalf("task should succeed: %+v", result)
	}
	for _, label := range []string{
		"config_repairs_available", "workspace_detritus", "plugins_skills",
		"security_findings", "autonomic_recommendation", "disk_reclaimable", "scratchpad_lifecycle",
	} {
		if strings.Contains(result.Message, label) {
			t.Errorf("a silent hook still emitted %q: %q", label, result.Message)
		}
	}
}
