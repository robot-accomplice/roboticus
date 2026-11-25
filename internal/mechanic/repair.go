// Package mechanic holds the shared database-repair core invoked by both the
// `kopos mechanic --repair` CLI surface and the agent-invocable self-repair
// tool. It is the single home for the consolidated maintenance + hygiene +
// dead-letter + integrity-recheck pass so neither surface duplicates the repair
// logic (DRY). Install-layout and toolchain repairs remain CLI-only concerns and
// live in the cmd layer; this package owns only the database-state repair that
// is safe to run from the daemon's own connection.
package mechanic

import (
	"context"
	"strings"
	"time"

	"kopos/internal/core"
	"kopos/internal/db"
)

// RepairOptions configures a database-repair pass.
type RepairOptions struct {
	// Prune clears expired cron leases and old abuse events during maintenance.
	Prune bool
	// FullVacuum runs a full VACUUM (exclusive lock, rewrites the file). Only the
	// offline/local CLI path sets this. When false, RunDatabaseRepair uses the
	// online-safe incremental vacuum — the mode the daemon-resident agent tool
	// must use so it never takes an exclusive lock on the live database.
	FullVacuum bool
	// QuarantineRetentionDays bounds quarantine-retention purging in hygiene.
	QuarantineRetentionDays int
	// SessionRetentionDays bounds how long a dormant conversation is kept before the
	// hygiene reap deletes it (sessions.retention_days). 0 = the configured default.
	SessionRetentionDays int
	// MemoryRetention is memory.retention (cold, stale and per-category windows). nil = built-in defaults.
	MemoryRetention *core.MemoryRetentionConfig
}

// DeadLetterStatus reports the delivery dead-letter queue depth after repair.
type DeadLetterStatus struct {
	Count           int64  `json:"count"`
	OldestCreatedAt string `json:"oldest_created_at,omitempty"`
}

// RepairReport is the structured result of a database-repair pass.
type RepairReport struct {
	Maintenance               db.MaintenanceReport `json:"maintenance"`
	Hygiene                   db.HygieneReport     `json:"hygiene"`
	DeadLetters               DeadLetterStatus     `json:"dead_letters"`
	OutboundDeadLetters       DeadLetterStatus     `json:"outbound_dead_letters"`
	IntegrityRecheck          string               `json:"integrity_recheck"`
	IntegrityRecheckHealthy   bool                 `json:"integrity_recheck_healthy"`
	IntegrityRecheckTransient bool                 `json:"integrity_recheck_transient,omitempty"`
}

// RunDatabaseRepair performs the consolidated database-repair pass against the
// given store's own connection: maintenance (snapshot-safe integrity check, FTS
// rebuild, optional prune, vacuum), operator hygiene repairs, a dead-letter
// queue summary, and a post-repair integrity recheck.
//
// It fails loud: any maintenance or hygiene step error is returned, never
// silently swallowed. It is the single repair routine shared by the CLI
// (local, no-daemon path) and the agent self-repair tool (daemon-resident).
func RunDatabaseRepair(ctx context.Context, store *db.Store, opts RepairOptions) (RepairReport, error) {
	var report RepairReport

	maintenance, err := store.RunMaintenance(ctx, db.MaintenanceOptions{
		Prune:      opts.Prune,
		Vacuum:     !opts.FullVacuum,
		FullVacuum: opts.FullVacuum,
	})
	if err != nil {
		return report, err
	}
	report.Maintenance = maintenance

	hygiene, err := store.RunHygiene(ctx, db.RetentionPolicy{
		QuarantineDays: opts.QuarantineRetentionDays,
		SessionDays:    opts.SessionRetentionDays,
		Memory:         opts.MemoryRetention,
	}, time.Now().UTC())
	if err != nil {
		return report, err
	}
	report.Hygiene = hygiene

	count, oldest, err := db.NewRouteQueries(store).DeadLetterSummary(ctx)
	if err != nil {
		return report, err
	}
	report.DeadLetters = DeadLetterStatus{Count: count, OldestCreatedAt: oldest}

	outCount, outOldest, err := db.NewOutboundWriteRepository(store).DeadLetterSummary(ctx)
	if err != nil {
		return report, err
	}
	report.OutboundDeadLetters = DeadLetterStatus{Count: outCount, OldestCreatedAt: outOldest}

	// Deep integrity recheck with transient-race disambiguation: the bare
	// PRAGMA integrity_check used to false-positive an "fts5: checksum mismatch"
	// when this pass shared the DB with a live daemon (a concurrent-read artifact,
	// not corruption). DeepIntegrityRecheck re-verifies a consistent snapshot to
	// tell a real defect from a live race, and reads every result row.
	recheck, err := store.DeepIntegrityRecheck(ctx)
	if err != nil {
		return report, err
	}
	report.IntegrityRecheck = strings.Join(recheck.Lines, "; ")
	report.IntegrityRecheckHealthy = recheck.Healthy
	report.IntegrityRecheckTransient = recheck.Transient

	return report, nil
}
