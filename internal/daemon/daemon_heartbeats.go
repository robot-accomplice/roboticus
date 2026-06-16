package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
)

func (d *Daemon) consolidationHeartbeatInterval() time.Duration {
	if secs := d.cfg.Heartbeat.MemoryIntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if secs := d.cfg.Heartbeat.IntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return time.Hour
}

func (d *Daemon) treasuryRefreshEnabled() bool {
	return d.cfg.Heartbeat.TreasuryIntervalSeconds > 0
}

func (d *Daemon) treasuryRefreshInterval() time.Duration {
	if secs := d.cfg.Heartbeat.TreasuryIntervalSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func (d *Daemon) newTreasuryRefresh() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.TreasuryLoopTask{Store: d.store}
	interval := d.treasuryRefreshInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Financial = interval
	return daemon, intervals, func() *schedule.TickContext {
		return &schedule.TickContext{
			SurvivalTier: core.SurvivalTierStable,
			Timestamp:    time.Now(),
		}
	}
}

func (d *Daemon) newConsolidationHeartbeat() (*schedule.HeartbeatDaemon, schedule.DomainIntervals, func() *schedule.TickContext) {
	task := &schedule.MemoryLoopTask{
		Consolidate: func(ctx context.Context, force bool) string {
			report := pipeline.RunMemoryConsolidation(ctx, d.store, force, pipeline.ConsolidationOpts{
				EmbedClient: d.embedClient,
				LLMService:  d.llm,
			})
			event := log.Info()
			if report.Indexed == 0 && report.Deduped == 0 && report.Promoted == 0 && report.Pruned == 0 {
				event = log.Debug()
			}
			event.
				Int("indexed", report.Indexed).
				Int("deduped", report.Deduped).
				Int("promoted", report.Promoted).
				Int("pruned", report.Pruned).
				Msg("memory curation completed")
			return fmt.Sprintf("indexed=%d deduped=%d promoted=%d pruned=%d", report.Indexed, report.Deduped, report.Promoted, report.Pruned)
		},
	}
	interval := d.consolidationHeartbeatInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Memory = interval
	return daemon, intervals, func() *schedule.TickContext {
		return &schedule.TickContext{
			SurvivalTier: core.SurvivalTierStable,
			Timestamp:    time.Now(),
		}
	}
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
			report, err := d.store.RunHygiene(ctx, d.cfg.Mechanic.QuarantineRetentionDays, time.Now().UTC())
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
	}
	interval := d.maintenanceHeartbeatInterval()
	daemon := schedule.NewHeartbeatDaemon(interval, []schedule.HeartbeatTask{task})
	intervals := schedule.DefaultDomainIntervals()
	intervals.Memory = interval
	return daemon, intervals, func() *schedule.TickContext {
		return &schedule.TickContext{
			SurvivalTier: core.SurvivalTierStable,
			Timestamp:    time.Now(),
		}
	}
}

// runConsolidationHeartbeat runs memory curation on a periodic schedule.
// Matches Rust's heartbeat-triggered MemoryPrune signal.
func (d *Daemon) runConsolidationHeartbeat(ctx context.Context) {
	// Initial delay to let the system settle after startup.
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}

	daemon, intervals, tickCtxFn := d.newConsolidationHeartbeat()
	log.Info().Dur("interval", intervals.Memory).Msg("memory curation heartbeat started")
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
}

func (d *Daemon) runTreasuryRefresh(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}

	daemon, intervals, tickCtxFn := d.newTreasuryRefresh()
	log.Info().Dur("interval", intervals.Financial).Msg("treasury refresh loop started")
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
}

func (d *Daemon) runMaintenanceHeartbeat(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}

	daemon, intervals, tickCtxFn := d.newMaintenanceHeartbeat()
	log.Info().Dur("interval", intervals.Memory).Msg("maintenance heartbeat started")
	daemon.RunDistributed(ctx, intervals, tickCtxFn)
}
