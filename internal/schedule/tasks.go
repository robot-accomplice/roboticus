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
	lastBackup             time.Time
	lastIntegrity          time.Time
	lastHygiene            time.Time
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
		t.lastHygiene = time.Now()
		if report, err := t.Hygiene(ctx); err != nil {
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

	var integrityMsg string
	if t.Database != nil && t.shouldRunIntegrity() {
		t.lastIntegrity = time.Now()
		healthy, quickCheck, err := t.Database.CheckDatabaseIntegrity(ctx)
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
		t.lastBackup = time.Now()
		path, err := t.Database.CreateVerifiedDatabaseBackup(ctx, t.BackupDir, t.BackupRetention, t.BackupMaxCount, "maintenance")
		if err != nil {
			return TaskResult{Success: false, Message: fmt.Sprintf("database backup failed: %v", err)}
		}
		if strings.TrimSpace(path) != "" {
			backupMsg = " backup=" + path
		}
	}

	return TaskResult{
		Success: true,
		Message: fmt.Sprintf("leases_cleared=%d%s%s%s%s%s%s%s", leases, hygieneMsg, configRepairMsg, workspaceDetritusMsg, pluginsSkillsMsg, securityMsg, integrityMsg, backupMsg),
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

// ---------------------------------------------------------------------------
// SessionGovernorTask — session rotation/governance.
// Matches Rust's session loop: closes stale sessions, enforces max session age.
// ---------------------------------------------------------------------------

type SessionGovernorTask struct {
	Store         DB
	MaxSessionAge time.Duration // default 24h
	ResetSchedule string        // optional cron expression for session rotation
}

func (t *SessionGovernorTask) Kind() HeartbeatTaskKind { return TaskSessionGovernor }

func (t *SessionGovernorTask) Run(ctx context.Context, tctx *TickContext) TaskResult {
	if t.Store == nil {
		return TaskResult{Success: false, Message: "no store configured"}
	}

	maxAge := t.MaxSessionAge
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}

	cutoff := time.Now().Add(-maxAge).Format(time.RFC3339)

	// Mark stale sessions as expired.
	res, err := t.Store.ExecContext(ctx,
		`UPDATE sessions SET status = 'expired'
		 WHERE status = 'active' AND updated_at < ?`, cutoff)
	expired := int64(0)
	if err == nil {
		expired, _ = res.RowsAffected()
	}

	if expired > 0 {
		log.Debug().Int64("expired", expired).Msg("session governor: expired stale sessions")
	}

	// Session rotation via reset_schedule cron expression.
	rotated := int64(0)
	if t.ResetSchedule != "" && matchesCron(t.ResetSchedule, tctx.Timestamp) {
		// Archive the current active session and create a new one.
		res, err := t.Store.ExecContext(ctx,
			`UPDATE sessions SET status = 'archived', updated_at = datetime('now')
			 WHERE status = 'active'
			 ORDER BY updated_at DESC LIMIT 1`)
		if err == nil {
			rotated, _ = res.RowsAffected()
		}
		if rotated > 0 {
			// Create a fresh session.
			if _, err := t.Store.ExecContext(ctx,
				`INSERT INTO sessions (id, status, created_at, updated_at)
				 VALUES (hex(randomblob(16)), 'active', datetime('now'), datetime('now'))`); err != nil {
				log.Warn().Err(err).Msg("session governor: failed to create rotated session")
			}
			log.Debug().Str("schedule", t.ResetSchedule).Msg("session governor: rotated session via reset_schedule")
		}
	}

	return TaskResult{
		Success: true,
		Message: fmt.Sprintf("expired=%d rotated=%d", expired, rotated),
	}
}
