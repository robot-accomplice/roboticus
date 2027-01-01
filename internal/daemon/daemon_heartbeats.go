package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
)

// heartbeatStartupDelay lets the system settle after startup before the first
// distributed heartbeat tick fires.
const heartbeatStartupDelay = 30 * time.Second

// stableTickContext builds the per-tick context shared by every heartbeat loop:
// a stable survival tier stamped at the current time.
func stableTickContext() *schedule.TickContext {
	return &schedule.TickContext{
		SurvivalTier: core.SurvivalTierStable,
		Timestamp:    time.Now(),
	}
}

// runHeartbeatLoop applies the common startup-delay → build → log → run shape
// shared by every heartbeat. The build closure supplies the heartbeat's
// distinct daemon, intervals, and tick-context factory; logFn emits the
// heartbeat's distinct start log from the resolved intervals.
func (d *Daemon) runHeartbeatLoop(
	ctx context.Context,
	build func() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext),
	logFn func(intervals schedule.DomainIntervals),
) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(heartbeatStartupDelay):
	}

	daemon, intervals, tickCtxFn := build()
	if d.store != nil {
		daemon.SetResultRecorder(func(rctx context.Context, kind schedule.HeartbeatTaskKind, res schedule.TaskResult, dur time.Duration) {
			metrics := fmt.Sprintf(`{"duration_ms":%d}`, dur.Milliseconds())
			if err := d.store.RecordHeartbeatTaskResult(core.WithDBWriter(rctx, core.DBWriterHeartbeat), string(kind), res.Success, res.Message, metrics); err != nil {
				log.Debug().Err(err).Str("task", string(kind)).Msg("heartbeat result persistence failed")
			}
		})
	}
	logFn(intervals)
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
}

func (d *Daemon) consolidationHeartbeatInterval() time.Duration {
	if secs := d.cfg.Heartbeat.MemoryIntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if secs := d.cfg.Heartbeat.IntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return time.Hour
}

func (d *Daemon) newConsolidationHeartbeat() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.MemoryLoopTask{
		Consolidate: func(ctx context.Context, force bool) string {
			// Defer LLM memory curation while a user turn or model exercise benchmark is in flight:
			// on a single-slot local host it serializes behind live/timed calls on the one inference
			// slot (#222). force bypasses the interval gate, NOT this quiescence safety.
			if deferred, reason := d.backgroundInferenceDeferred(ctx); deferred {
				log.Debug().Str("reason", reason).Msg("memory curation: deferred")
				return "deferred: " + reason
			}
			report := pipeline.RunMemoryConsolidation(ctx, d.store, force, d.consolidationOpts(ctx))
			d.triggerAgencyAfterDreaming(report)
			return logCurationReport(report)
		},
	}
	interval := d.consolidationHeartbeatInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Memory = interval
	return daemon, intervals, stableTickContext
}

func (d *Daemon) maintenanceHeartbeatEnabled() bool {
	return d.cfg.Heartbeat.MaintenanceIntervalSeconds > 0 || d.cfg.Heartbeat.IntervalSeconds > 0
}

func (d *Daemon) maintenanceHeartbeatInterval() time.Duration {
	if secs := d.cfg.Heartbeat.MaintenanceIntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if secs := d.cfg.Heartbeat.IntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func (d *Daemon) newMaintenanceHeartbeat() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.MaintenanceLoopTask{
		Store:             d.store,
		Database:          d.store,
		BackupsEnabled:    d.cfg.Backups.Enabled,
		BackupDir:         d.cfg.Backups.Directory,
		BackupRetention:   d.cfg.Backups.RetentionDays,
		BackupMaxCount:    d.cfg.Backups.MaxCount,
		BackupInterval:    time.Duration(d.cfg.Backups.DatabaseSnapshotIntervalMinutes) * time.Minute,
		IntegrityInterval: time.Duration(d.cfg.Backups.IntegrityCheckIntervalMinutes) * time.Minute,
		RepairDerived: func(ctx context.Context, repair bool) (string, string, error) {
			report, err := d.store.RepairDerivedStructures(ctx, repair)
			return report.Status, report.Detail, err
		},
		// Periodic self-heal: the same RunHygiene pipeline behind
		// `mechanic --repair`, so repair classes reach every install without
		// operator action (daily cadence).
		Hygiene: func(ctx context.Context) (string, error) {
			report, err := d.store.RunHygiene(ctx, db.RetentionPolicy{
				QuarantineDays:        d.cfg.Mechanic.QuarantineRetentionDays,
				SessionDays:           d.cfg.Sessions.RetentionDays,
				FinancialDays:         d.cfg.Retention.FinancialDays,
				AuditDays:             d.cfg.Retention.AuditDays,
				SecurityDays:          d.cfg.Retention.SecurityDays,
				ScratchpadArchiveDays: d.cfg.Retention.ScratchpadArchiveDays,
				Memory:                &d.cfg.Memory.Retention,
			}, time.Now().UTC())
			if err != nil {
				return "", err
			}
			return fmt.Sprintf(
				"staled=%d quarantined=%d accretion_pruned=%d churn_questions_removed=%d decisions_pruned=%d",
				report.StaledMemories+report.VolatileToolEventStaled,
				report.QuarantinedRows+report.VolatileToolEventQuarantined,
				report.AgencyAccretionPruned, report.AgencyChurnQuestionsRemoved, report.AgencyDecisionsPruned), nil
		},
		HygieneInterval: 24 * time.Hour,
		// Report-only: surface that the persisted config has invalid values the
		// mechanic could heal, WITHOUT auto-rewriting (prompt-first). The operator
		// runs `roboticus mechanic repair` to apply the proposal.
		ConfigRepairsReport: d.reportConfigRepairsAvailable,
		// Report-only: surface that the agent workspace holds unambiguous
		// detritus the mechanic could quarantine, WITHOUT moving anything
		// (prompt-first). The operator runs `roboticus mechanic repair`.
		WorkspaceDetritusReport: d.reportWorkspaceDetritusAvailable,
		// Report-only: surface dead plugins / stale skills the mechanic could
		// reconcile, WITHOUT acting (prompt-first). The operator runs
		// `roboticus mechanic repair`.
		PluginsSkillsReport: d.reportPluginsSkillsAvailable,
		// Report-only: surface security posture findings, WITHOUT changing any
		// security config (the security domain never mutates). The operator runs
		// `roboticus mechanic check`.
		SecurityFindingsReport: d.reportSecurityFindingsAvailable,
		// Report-only: surface a self-heal the mechanic CONCLUDED from recorded
		// diagnostics (e.g. a memory-pressure ctx_size reduction), WITHOUT applying it
		// (the autonomic domain rewrites config; prompt-first). The operator applies via
		// `roboticus mechanic --repair`.
		AutonomicReport: d.reportAutonomicAvailable,
		// Report-only: surface how much disk the mechanic could reclaim from stale
		// safety/undo artifacts, WITHOUT deleting anything (the disk domain deletes
		// files; prompt-first). The operator applies via `roboticus mechanic --repair`.
		DiskReclaimReport: d.reportDiskReclaimAvailable,
		// Report-only: surface stuck scratchpad lifecycle state (orphaned, stranded,
		// undistilled backlog, reclaimable husks, unqueryable tags), WITHOUT moving or
		// deleting rows (prompt-first). The operator applies via
		// `roboticus mechanic repair`.
		ScratchpadReport:       d.reportScratchpadAvailable,
		MechanicReportInterval: time.Duration(d.cfg.Heartbeat.MechanicReportIntervalMinutes) * time.Minute,
		// Rule 14: alarm when a maintenance tick outlasts its own interval — a pass that
		// overruns is contending with live turns on a small box, a real degradation.
		OverrunBudget: d.maintenanceHeartbeatInterval(),
	}
	interval := d.maintenanceHeartbeatInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Memory = interval
	return daemon, intervals, stableTickContext
}

// runConsolidationHeartbeat runs memory curation on a periodic schedule.
// Matches Rust's heartbeat-triggered MemoryPrune signal.
func (d *Daemon) runConsolidationHeartbeat(ctx context.Context) {
	d.runHeartbeatLoop(ctx, d.newConsolidationHeartbeat, func(intervals schedule.DomainIntervals) {
		log.Info().Dur("interval", intervals.Memory).Msg("memory curation heartbeat started")
	})
}

func (d *Daemon) runMaintenanceHeartbeat(ctx context.Context) {
	d.runHeartbeatLoop(ctx, d.newMaintenanceHeartbeat, func(intervals schedule.DomainIntervals) {
		log.Info().Dur("interval", intervals.Memory).Msg("maintenance heartbeat started")
	})
}
