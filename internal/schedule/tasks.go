package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// ---------------------------------------------------------------------------
// Concrete HeartbeatTask implementations matching Rust's heartbeat task bodies.
// Each task is a thin adapter: the heavy lifting lives in pipeline/daemon code
// and these tasks just invoke it on the heartbeat cadence.
// ---------------------------------------------------------------------------

// DB is the minimal database interface needed by heartbeat tasks.
// Avoids importing internal/db directly.
type DB interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type DBMaintenance interface {
	CheckDatabaseIntegrity(ctx context.Context) (healthy bool, quickCheck []string, err error)
	CreateVerifiedDatabaseBackup(ctx context.Context, dir string, retentionDays int, maxCount int, reason string) (path string, err error)
}

type DerivedRepairFunc func(ctx context.Context, repair bool) (status string, detail string, err error)

// ---------------------------------------------------------------------------
// TreasuryLoopTask — reads wallet balance from DB cache, logs state.
// Matches Rust's treasury loop: reads wallet balance, persists state.
// Actual on-chain polling is done by wallet_poller.go; this task reads the
// cached balances and logs them for observability.
// ---------------------------------------------------------------------------

type TreasuryLoopTask struct {
	Store DB
}

func (t *TreasuryLoopTask) Kind() HeartbeatTaskKind { return TaskSurvivalCheck }

func (t *TreasuryLoopTask) Run(ctx context.Context, tctx *TickContext) TaskResult {
	if t.Store == nil {
		return TaskResult{Success: false, Message: "no store configured"}
	}
	// Background treasury-refresh writer: yields the serialized writer to startup and
	// the inference path so the balance-refresh write never stalls a turn.
	ctx = core.WithDBWriter(ctx, core.DBWriterTreasury)

	var usdcBalance float64
	row := t.Store.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(balance), 0) FROM wallet_balances WHERE symbol = 'USDC'`)
	if err := row.Scan(&usdcBalance); err != nil {
		return TaskResult{Success: false, Message: fmt.Sprintf("query usdc balance: %v", err)}
	}

	tctx.USDCBalance = usdcBalance

	var nativeBalance float64
	nRow := t.Store.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(balance), 0) FROM wallet_balances WHERE is_native = 1`)
	if err := nRow.Scan(&nativeBalance); err != nil {
		return TaskResult{Success: false, Message: fmt.Sprintf("query native balance: %v", err)}
	}

	// Read aToken/yield balance for persistence.
	var atokenBalance float64
	aRow := t.Store.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(balance), 0) FROM wallet_balances WHERE symbol LIKE 'a%' OR symbol LIKE 'st%'`)
	_ = aRow.Scan(&atokenBalance)

	// Persist treasury state to DB (Rust parity: treasury loop writes state).
	_, err := t.Store.ExecContext(ctx,
		`INSERT INTO treasury_state (id, usdc_balance, native_balance, atoken_balance, survival_tier, updated_at)
		 VALUES (1, ?, ?, ?, ?, datetime('now'))
		 ON CONFLICT(id) DO UPDATE SET
		   usdc_balance = excluded.usdc_balance,
		   native_balance = excluded.native_balance,
		   atoken_balance = excluded.atoken_balance,
		   survival_tier = excluded.survival_tier,
		   updated_at = datetime('now')`,
		usdcBalance, nativeBalance, atokenBalance, tctx.SurvivalTier.String())
	if err != nil {
		log.Debug().Err(err).Msg("treasury loop: state persistence failed (table may not exist)")
	}

	log.Debug().
		Float64("usdc_balance", usdcBalance).
		Float64("native_balance", nativeBalance).
		Float64("atoken_balance", atokenBalance).
		Str("tier", tctx.SurvivalTier.String()).
		Msg("treasury loop: balance refresh")

	return TaskResult{Success: true, Message: fmt.Sprintf("usdc=%.4f native=%.4f atoken=%.4f", usdcBalance, nativeBalance, atokenBalance)}
}

// ---------------------------------------------------------------------------
// YieldLoopTask — checks aToken balance for earned yield.
// Matches Rust's yield loop. Reads from wallet_balances for any yield-bearing
// token entries.
// ---------------------------------------------------------------------------

type YieldLoopTask struct {
	Store DB
}

func (t *YieldLoopTask) Kind() HeartbeatTaskKind { return TaskYield }

func (t *YieldLoopTask) Run(ctx context.Context, _ *TickContext) TaskResult {
	if t.Store == nil {
		return TaskResult{Success: false, Message: "no store configured"}
	}

	// Check for yield-bearing token balances (aTokens, staked positions).
	var yieldBalance float64
	row := t.Store.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(balance), 0) FROM wallet_balances WHERE symbol LIKE 'a%' OR symbol LIKE 'st%'`)
	if err := row.Scan(&yieldBalance); err != nil {
		return TaskResult{Success: false, Message: fmt.Sprintf("query yield: %v", err)}
	}

	log.Debug().
		Float64("yield_balance", yieldBalance).
		Msg("yield loop: balance check")

	return TaskResult{Success: true, Message: fmt.Sprintf("yield=%.6f", yieldBalance)}
}

// ---------------------------------------------------------------------------
// MemoryLoopTask — runs memory consolidation.
// Matches Rust's memory loop. Delegates to the consolidation function that
// must be injected to avoid importing pipeline directly.
// ---------------------------------------------------------------------------

// ConsolidationFunc runs memory consolidation and returns a summary string.
type ConsolidationFunc func(ctx context.Context, force bool) string

type MemoryLoopTask struct {
	Consolidate ConsolidationFunc
}

func (t *MemoryLoopTask) Kind() HeartbeatTaskKind { return TaskMemoryPrune }

func (t *MemoryLoopTask) Run(ctx context.Context, _ *TickContext) TaskResult {
	if t.Consolidate == nil {
		return TaskResult{Success: false, Message: "no consolidation function configured"}
	}

	summary := t.Consolidate(ctx, false)
	log.Debug().Str("summary", summary).Msg("memory loop: consolidation completed")

	return TaskResult{Success: true, Message: summary}
}

// ---------------------------------------------------------------------------
// MaintenanceLoopTask — cache eviction and metric snapshot.
// Matches Rust's maintenance loop.
// ---------------------------------------------------------------------------

type MaintenanceLoopTask struct {
	Store             DB
	Database          DBMaintenance
	BackupsEnabled    bool
	BackupDir         string
	BackupRetention   int
	BackupMaxCount    int
	BackupInterval    time.Duration
	IntegrityInterval time.Duration
	RepairDerived     DerivedRepairFunc
	// Hygiene runs the operator-grade RunHygiene repair pipeline on its own
	// cadence so every install self-heals without anyone running
	// `mechanic --repair` by hand (v1.1.1: until now hygiene was on-demand
	// only, so shipped repair classes never reached installs whose operators
	// did not know to invoke them). Returns a short report string.
	Hygiene         func(ctx context.Context) (string, error)
	HygieneInterval time.Duration
	// ConfigRepairsReport reports how many persisted-config repairs are available
	// (invalid threat_caution_ceiling / claim-authority values that the mechanic
	// could heal). It is REPORT-ONLY by contract: prompt-first means the heartbeat
	// must never auto-rewrite the operator's TOML, so this hook only surfaces a
	// count + short summary the operator can act on by running
	// `roboticus mechanic config-repair`. Returns "" when nothing is available.
	ConfigRepairsReport func(ctx context.Context) string
	// WorkspaceDetritusReport reports how many unambiguous workspace-detritus
	// files the mechanic could quarantine. It is REPORT-ONLY by the same
	// prompt-first contract: the workspace domain MOVES the operator's files, so
	// the heartbeat must never act — this hook only surfaces a count the operator
	// can act on by running `roboticus mechanic workspace`. Returns "" when none.
	WorkspaceDetritusReport func(ctx context.Context) string
	// PluginsSkillsReport reports how many dead plugins / stale skills the
	// mechanic could reconcile. REPORT-ONLY by the same prompt-first contract: the
	// plugins-skills domain quarantines plugins and disables skills, so the
	// heartbeat must never act — this hook only surfaces a count the operator can
	// act on by running `roboticus mechanic plugins-skills`. Returns "" when none.
	PluginsSkillsReport func(ctx context.Context) string
	// SecurityFindingsReport reports how many security posture findings exist.
	// REPORT-ONLY by the security domain's hard contract (it NEVER mutates): this
	// hook only surfaces a count the operator reviews via
	// `roboticus mechanic security`. Returns "" when none.
	SecurityFindingsReport func(ctx context.Context) string
	// AutonomicReport surfaces a self-healing recommendation the mechanic CONCLUDED from
	// recorded diagnostics (e.g. reduce local_chat_host.ctx_size under sustained memory
	// saturation). REPORT-ONLY on the heartbeat by the same prompt-first contract: the
	// autonomic domain rewrites config, so the heartbeat never applies it — this hook only
	// surfaces the recommendation the operator applies via `roboticus mechanic --repair`.
	// Returns "" when the host is healthy.
	AutonomicReport func(ctx context.Context) string
	// DiskReclaimReport surfaces how much disk the mechanic DISK domain could reclaim
	// from stale safety/undo artifacts (over-retention DB snapshots, corruption
	// forensics, recovery snapshots, unpruned config backups, orphaned model weights).
	// REPORT-ONLY on the heartbeat: the disk domain DELETES files, so prompt-first
	// forbids the heartbeat from acting — this hook only surfaces the reclaimable
	// amount the operator applies via `roboticus mechanic --repair`. Returns "" when
	// nothing is over-retention.
	DiskReclaimReport func(ctx context.Context) string
	// ScratchpadReport surfaces stuck scratchpad lifecycle state the mechanic found:
	// orphaned pads whose session row is gone (unreachable AND immortal, since the
	// expiry sweep joins sessions), stranded pads whose session ended without archiving,
	// an undistilled archive backlog, reclaimable husks, and pads whose tags are
	// unparseable and therefore unqueryable. REPORT-ONLY on the heartbeat by the same
	// prompt-first contract as the other propose-only domains: the repairs move and
	// delete rows, so the operator applies them via `roboticus mechanic scratchpad`.
	// Returns "" when the lifecycle is healthy.
	ScratchpadReport func(ctx context.Context) string
	// OverrunBudget is the wall-clock budget for a single maintenance tick. When >0 and a
	// completing tick exceeds it, Run alarms (Rule 14): background maintenance contending
	// with live turns on a small box is a real degradation the operator must see, not a
	// silent slowdown. 0 disables the alarm.
	OverrunBudget time.Duration
	// Now returns the current time; overridable in tests for a deterministic elapsed.
	// nil = time.Now.
	Now           func() time.Time
	lastBackup    time.Time
	lastIntegrity time.Time
	lastHygiene   time.Time
}

// clock returns the current time, using the injectable Now (tests) or time.Now.
func (t *MaintenanceLoopTask) clock() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// maintenanceOverrunAlarm reports whether a tick that took elapsed overran budget, with an
// operator-facing detail. A zero/negative budget disables the alarm (returns "", false). Pure
// so the alarm threshold is deterministically testable independent of the wall clock.
func maintenanceOverrunAlarm(elapsed, budget time.Duration) (string, bool) {
	if budget <= 0 || elapsed <= budget {
		return "", false
	}
	return fmt.Sprintf("took %s > budget %s", elapsed.Round(time.Millisecond), budget.Round(time.Millisecond)), true
}

func (t *MaintenanceLoopTask) shouldRunHygiene() bool {
	if t.Hygiene == nil || t.HygieneInterval <= 0 {
		return false
	}
	return t.lastHygiene.IsZero() || time.Since(t.lastHygiene) >= t.HygieneInterval
}

func (t *MaintenanceLoopTask) Kind() HeartbeatTaskKind { return TaskCacheEvict }

func (t *MaintenanceLoopTask) Run(ctx context.Context, _ *TickContext) TaskResult {
	if t.Store == nil {
		return TaskResult{Success: false, Message: "no store configured"}
	}
	start := t.clock()

	// Clean up expired leases.
	res2, err2 := t.Store.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_holder = NULL, lease_expires_at = NULL
		 WHERE lease_expires_at IS NOT NULL AND lease_expires_at < datetime('now')`)
	leases := int64(0)
	if err2 == nil {
		leases, _ = res2.RowsAffected()
	}

	log.Debug().
		Int64("leases_cleared", leases).
		Msg("maintenance loop: cleanup")

	var hygieneMsg string
	if t.shouldRunHygiene() {
		report, err := t.Hygiene(ctx)
		// Completion-gate: stamp the interval clock AFTER the work returns (even on
		// error), not before it starts. shouldRunHygiene gates on time.Since(lastHygiene)
		// >= interval; stamping at START meant an overrun (the judge flood: N files x
		// ~6-7s each >> the 60s interval) left time.Since already >= interval at
		// completion, so the very next tick refired immediately -> back-to-back runs with
		// ZERO recovery gap, amplifying the storm. Measured from completion, every run now
		// gets a full inter-run interval regardless of how long it took. (Run itself is
		// invoked synchronously by the heartbeat, so it never overlaps itself.)
		t.lastHygiene = time.Now()
		if err != nil {
			log.Warn().Err(err).Msg("maintenance loop: hygiene failed")
			hygieneMsg = " hygiene_error=" + err.Error()
		} else if report != "" {
			log.Info().Str("report", report).Msg("maintenance loop: hygiene complete")
			hygieneMsg = " hygiene=" + report
		}
	}

	// Report-only config-repair surfacing: prompt-first means the heartbeat never
	// writes the TOML, so this only tells the operator repairs are available.
	var configRepairMsg string
	if t.ConfigRepairsReport != nil {
		if summary := t.ConfigRepairsReport(ctx); summary != "" {
			configRepairMsg = " config_repairs_available=" + summary
		}
	}

	// Report-only workspace-detritus surfacing: prompt-first means the heartbeat
	// never moves the operator's files, so this only tells the operator detritus
	// is available to quarantine via `roboticus mechanic workspace`.
	var workspaceDetritusMsg string
	if t.WorkspaceDetritusReport != nil {
		if summary := t.WorkspaceDetritusReport(ctx); summary != "" {
			workspaceDetritusMsg = " workspace_detritus_available=" + summary
		}
	}

	// Report-only plugins/skills surfacing: prompt-first means the heartbeat never
	// quarantines plugins or retires skills; this only tells the operator
	// reconciliation candidates are available via `roboticus mechanic plugins-skills`.
	var pluginsSkillsMsg string
	if t.PluginsSkillsReport != nil {
		if summary := t.PluginsSkillsReport(ctx); summary != "" {
			pluginsSkillsMsg = " plugins_skills_available=" + summary
		}
	}

	// Report-only security surfacing: the security domain NEVER mutates, so this
	// only tells the operator posture findings exist to review via
	// `roboticus mechanic security`.
	var securityMsg string
	if t.SecurityFindingsReport != nil {
		if summary := t.SecurityFindingsReport(ctx); summary != "" {
			securityMsg = " security_findings=" + summary
		}
	}

	// Report-only autonomic surfacing: the autonomic domain rewrites config, so the
	// heartbeat never applies it; this only tells the operator a self-heal is recommended
	// (apply via `roboticus mechanic --repair`).
	var autonomicMsg string
	if t.AutonomicReport != nil {
		if summary := t.AutonomicReport(ctx); summary != "" {
			autonomicMsg = " autonomic_recommendation=" + summary
		}
	}

	// Report-only disk-reclaim surfacing: the disk domain DELETES files, so the
	// heartbeat never applies it; this only tells the operator how much is
	// reclaimable (apply via `roboticus mechanic --repair`).
	var diskReclaimMsg string
	if t.DiskReclaimReport != nil {
		if summary := t.DiskReclaimReport(ctx); summary != "" {
			diskReclaimMsg = " disk_reclaimable=" + summary
		}
	}

	// Report-only scratchpad-lifecycle surfacing: the repairs move and delete rows, so the
	// heartbeat never applies them; this only tells the operator the lifecycle is stuck
	// (apply via `roboticus mechanic scratchpad`).
	var scratchpadMsg string
	if t.ScratchpadReport != nil {
		if summary := t.ScratchpadReport(ctx); summary != "" {
			scratchpadMsg = " scratchpad_lifecycle=" + summary
		}
	}

	var integrityMsg string
	if t.Database != nil && t.shouldRunIntegrity() {
		healthy, quickCheck, err := t.Database.CheckDatabaseIntegrity(ctx)
		t.lastIntegrity = time.Now() // completion-gate: measure the interval from completion (even on error), not start
		switch {
		case err != nil:
			return TaskResult{Success: false, Message: fmt.Sprintf("database integrity check failed: %v", err)}
		case !healthy:
			if t.RepairDerived != nil {
				status, detail, repairErr := t.RepairDerived(ctx, true)
				if repairErr != nil {
					return TaskResult{Success: false, Message: fmt.Sprintf("database quick_check failed: %s; derived repair failed: %v", strings.Join(quickCheck, " | "), repairErr)}
				}
				if status == "repaired" {
					integrityMsg = " integrity=repaired detail=" + detail
					break
				}
				return TaskResult{Success: false, Message: fmt.Sprintf("database quick_check failed: %s; derived repair status=%s detail=%s", strings.Join(quickCheck, " | "), status, detail)}
			}
			return TaskResult{Success: false, Message: fmt.Sprintf("database quick_check failed: %s", strings.Join(quickCheck, " | "))}
		default:
			integrityMsg = " integrity=ok"
		}
	}

	var backupMsg string
	if t.Database != nil && t.BackupsEnabled && t.shouldRunBackup() {
		path, err := t.Database.CreateVerifiedDatabaseBackup(ctx, t.BackupDir, t.BackupRetention, t.BackupMaxCount, "maintenance")
		t.lastBackup = time.Now() // completion-gate: measure the interval from completion (even on error), not start
		if err != nil {
			return TaskResult{Success: false, Message: fmt.Sprintf("database backup failed: %v", err)}
		}
		if strings.TrimSpace(path) != "" {
			backupMsg = " backup=" + path
		}
	}

	// Rule 14: record the tick's wall-clock cost, and ALARM when it overran its budget —
	// a maintenance pass that outlasts its interval is contending with live turns (the
	// judge-flood degradation), which must be visible, not silent.
	elapsed := t.clock().Sub(start)
	elapsedMsg := " elapsed=" + elapsed.Round(time.Millisecond).String()
	if detail, overran := maintenanceOverrunAlarm(elapsed, t.OverrunBudget); overran {
		log.Warn().
			Dur("elapsed", elapsed).
			Dur("budget", t.OverrunBudget).
			Msg("maintenance loop: tick OVERRAN its budget; background maintenance is contending with live turns; consider a longer maintenance interval or lighter passes")
		elapsedMsg += " overrun=" + detail
	}

	return TaskResult{
		Success: true,
		Message: fmt.Sprintf("leases_cleared=%d%s%s%s%s%s%s%s%s%s%s%s", leases, hygieneMsg, configRepairMsg, workspaceDetritusMsg, pluginsSkillsMsg, securityMsg, autonomicMsg, diskReclaimMsg, scratchpadMsg, integrityMsg, backupMsg, elapsedMsg),
	}
}

func (t *MaintenanceLoopTask) shouldRunIntegrity() bool {
	if t.IntegrityInterval <= 0 {
		return false
	}
	return t.lastIntegrity.IsZero() || time.Since(t.lastIntegrity) >= t.IntegrityInterval
}

func (t *MaintenanceLoopTask) shouldRunBackup() bool {
	if t.BackupInterval <= 0 {
		return false
	}
	return t.lastBackup.IsZero() || time.Since(t.lastBackup) >= t.BackupInterval
}

// ---------------------------------------------------------------------------
// MetricSnapshotTask — periodic metric snapshot for observability.
// ---------------------------------------------------------------------------

type MetricSnapshotTask struct {
	Store DB
}

func (t *MetricSnapshotTask) Kind() HeartbeatTaskKind { return TaskMetricSnapshot }

func (t *MetricSnapshotTask) Run(ctx context.Context, tctx *TickContext) TaskResult {
	if t.Store == nil {
		return TaskResult{Success: false, Message: "no store configured"}
	}

	payload, err := json.Marshal(map[string]any{
		"timestamp":      tctx.Timestamp.Format(time.RFC3339),
		"survival_tier":  tctx.SurvivalTier.String(),
		"credit_balance": tctx.CreditBalance,
		"usdc_balance":   tctx.USDCBalance,
	})
	if err != nil {
		return TaskResult{Success: false, Message: fmt.Sprintf("marshal snapshot: %v", err)}
	}

	// Record a metric snapshot row for historical tracking.
	_, err = t.Store.ExecContext(ctx,
		`INSERT INTO metric_snapshots (id, metrics_json, alerts_json)
		 VALUES (hex(randomblob(16)), ?, NULL)`,
		string(payload))
	if err != nil {
		// Table may not exist yet; this is non-fatal.
		log.Debug().Err(err).Msg("metric snapshot: insert skipped (table may not exist)")
		return TaskResult{Success: true, Message: "snapshot skipped (no table)"}
	}

	return TaskResult{Success: true, Message: "snapshot recorded"}
}
