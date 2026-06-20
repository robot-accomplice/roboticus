package configstate

import (
	"fmt"
	"time"

	"roboticus/internal/core"
)

// SystemJob describes one of the daemon's own config-driven recurring loops, as
// surfaced in the dashboard Scheduler page alongside user cron jobs. It is a
// faithful read-only projection of how the daemon derives each heartbeat's
// interval and enabled state — it does NOT fabricate a precise "next run", since
// the heartbeat loops are time.After-based and track no next-fire timestamp.
type SystemJob struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	IntervalMS  int64  `json:"interval_ms"`
	Cadence     string `json:"cadence"`
	Enabled     bool   `json:"enabled"`
}

// EnumerateSystemJobs returns the daemon's own recurring heartbeat jobs derived
// from cfg.Heartbeat / cfg.Backups. Interval and enabled rules are re-expressed
// from the daemon heartbeat helpers (consolidationHeartbeatInterval,
// treasuryRefreshEnabled/Interval, maintenanceHeartbeatEnabled/Interval) so the
// dashboard agrees with the running daemon without importing the daemon package.
func EnumerateSystemJobs(cfg *core.Config) []SystemJob {
	if cfg == nil {
		return []SystemJob{}
	}
	hb := cfg.Heartbeat

	memoryInterval := systemJobInterval(hb.MemoryIntervalSeconds, hb.IntervalSeconds, time.Hour)
	treasuryInterval := time.Duration(hb.TreasuryIntervalSeconds) * time.Second
	maintenanceInterval := systemJobInterval(hb.MaintenanceIntervalSeconds, hb.IntervalSeconds, 0)

	jobs := []SystemJob{
		{
			Name:        "Memory curation",
			Description: "Indexes, dedupes, promotes, and prunes memory on a periodic heartbeat.",
			Enabled:     true, // memory curation always runs (falls back to a 1h interval)
		},
		{
			Name:        "Treasury refresh",
			Description: "Refreshes wallet balance and treasury state from the chain.",
			Enabled:     hb.TreasuryIntervalSeconds > 0,
		},
		{
			Name:        "Maintenance",
			Description: "DB snapshot/backup, integrity check, and hygiene self-heal.",
			Enabled:     hb.MaintenanceIntervalSeconds > 0 || hb.IntervalSeconds > 0,
		},
	}

	jobs[0].setInterval(memoryInterval)
	jobs[1].setInterval(treasuryInterval)
	jobs[2].setInterval(maintenanceInterval)

	return jobs
}

// systemJobInterval mirrors the daemon's primary→fallback→default interval
// resolution: prefer the domain-specific seconds, else the shared
// IntervalSeconds, else the supplied default (0 = disabled).
func systemJobInterval(primarySecs, fallbackSecs int, def time.Duration) time.Duration {
	if primarySecs > 0 {
		return time.Duration(primarySecs) * time.Second
	}
	if fallbackSecs > 0 {
		return time.Duration(fallbackSecs) * time.Second
	}
	return def
}

func (j *SystemJob) setInterval(d time.Duration) {
	j.IntervalMS = d.Milliseconds()
	j.Cadence = formatCadence(d)
}

// formatCadence renders an honest "every Xm"/"every Xs"/"every Xh" string from a
// duration. A zero (disabled) interval has no cadence.
func formatCadence(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("every %dh", int64(d/time.Hour))
	case d%time.Minute == 0:
		return fmt.Sprintf("every %dm", int64(d/time.Minute))
	default:
		return fmt.Sprintf("every %ds", int64(d/time.Second))
	}
}
