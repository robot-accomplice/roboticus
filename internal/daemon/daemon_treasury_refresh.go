package daemon

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/schedule"
)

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
	return daemon, intervals, stableTickContext
}

func (d *Daemon) runTreasuryRefresh(ctx context.Context) {
	d.runHeartbeatLoop(ctx, d.newTreasuryRefresh, func(intervals schedule.DomainIntervals) {
		log.Info().Dur("interval", intervals.Financial).Msg("treasury refresh loop started")
	})
}
