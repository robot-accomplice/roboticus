package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

type DatabaseIntegrityReport struct {
	Healthy    bool
	QuickCheck []string
}

type DatabaseBackupOptions struct {
	Directory     string
	RetentionDays int
	MaxCount      int
	Reason        string
}

type DatabaseBackupReport struct {
	Path       string
	Verified   bool
	QuickCheck []string
}

// MaintenanceOptions controls the optional steps of RunMaintenance. The
// integrity check + FTS rebuild always run; pruning and vacuum are opt-in.
type MaintenanceOptions struct {
	// Prune clears expired cron leases and old abuse events.
	Prune bool
	// Vacuum runs PRAGMA incremental_vacuum — online-safe, used when the repair
	// is routed through the running daemon's own connection.
	Vacuum bool
	// FullVacuum runs a full VACUUM (rewrites the file, needs an exclusive lock).
	// Only the offline/local path (no running daemon) sets this. Takes precedence
	// over Vacuum.
	FullVacuum bool
}

// MaintenanceReport summarizes a RunMaintenance pass.
type MaintenanceReport struct {
	Healthy           bool     `json:"healthy"`
	QuickCheck        []string `json:"quick_check"`
	FTSRebuilt        bool     `json:"fts_rebuilt"`
	LeasesCleared     int64    `json:"leases_cleared"`
	AbuseEventsPruned int64    `json:"abuse_events_pruned"`
	Vacuumed          bool     `json:"vacuumed"`
	PageCount         int      `json:"page_count"`
	SizeMB            float64  `json:"size_mb"`
	Detail            string   `json:"detail,omitempty"`
}

// RunMaintenance is the single database-maintenance pipeline: snapshot-safe
// integrity check, FTS index rebuild (or derived-structure repair when the DB
// is unhealthy), optional stale-data pruning, and optional vacuum. It is the
// consolidated home for what used to live in the separate `defrag` command;
// `mechanic --repair` and the daemon maintenance endpoint both call it.
//
// It fails loud: any step error is returned (never silently swallowed), and an
// unhealthy database that cannot be repaired is surfaced in Healthy/Detail.
func (s *Store) RunMaintenance(ctx context.Context, opts MaintenanceOptions) (MaintenanceReport, error) {
	var rep MaintenanceReport

	// 1. Snapshot-safe integrity check (disambiguates transient live FTS/WAL
	// read races from real corruption — see DatabaseIntegrityReport).
	ir, err := s.DatabaseIntegrityReport(ctx)
	if err != nil {
		return rep, fmt.Errorf("integrity check: %w", err)
	}
	rep.Healthy = ir.Healthy
	rep.QuickCheck = ir.QuickCheck

	// 2. FTS: rebuild the index on a healthy DB; repair derived structures when
	// unhealthy. (Unconditional auto-rebuild-from-source for unparseable fts5
	// corruption is a deferred follow-up; today such cases surface in Detail.)
	if rep.Healthy {
		if _, err := s.ExecContext(ctx, "INSERT INTO memory_fts(memory_fts) VALUES ('rebuild')"); err != nil {
			return rep, fmt.Errorf("fts rebuild: %w", err)
		}
		rep.FTSRebuilt = true
	} else {
		drr, err := s.RepairDerivedStructures(ctx, true)
		if err != nil {
			return rep, fmt.Errorf("derived repair: %w", err)
		}
		rep.FTSRebuilt = drr.Status == "repaired"
		rep.Detail = "integrity " + drr.Status + ": " + drr.Detail
		if drr.Status == "repaired" {
			if ir2, e := s.DatabaseIntegrityReport(ctx); e == nil {
				rep.Healthy = ir2.Healthy
				rep.QuickCheck = ir2.QuickCheck
			}
		}
	}

	// 3. Optional pruning of stale operational rows.
	if opts.Prune {
		res, err := s.ExecContext(ctx,
			`UPDATE cron_jobs SET lease_holder = NULL, lease_expires_at = NULL
			 WHERE lease_expires_at IS NOT NULL AND lease_expires_at < datetime('now')`)
		if err != nil {
			return rep, fmt.Errorf("prune expired leases: %w", err)
		}
		rep.LeasesCleared, _ = res.RowsAffected()

		res, err = s.ExecContext(ctx,
			`DELETE FROM abuse_events WHERE created_at < datetime('now', '-30 days')`)
		if err != nil {
			return rep, fmt.Errorf("prune abuse events: %w", err)
		}
		rep.AbuseEventsPruned, _ = res.RowsAffected()
	}

	// 4. Optional vacuum. Full VACUUM only on the offline/local path; the
	// daemon-routed path uses online-safe incremental_vacuum.
	switch {
	case opts.FullVacuum:
		if _, err := s.ExecContext(ctx, "VACUUM"); err != nil {
			return rep, fmt.Errorf("vacuum: %w", err)
		}
		rep.Vacuumed = true
	case opts.Vacuum:
		if _, err := s.ExecContext(ctx, "PRAGMA incremental_vacuum"); err != nil {
			return rep, fmt.Errorf("incremental_vacuum: %w", err)
		}
		rep.Vacuumed = true
	}

	// 5. Size report.
	var pageSize int
	_ = s.QueryRowContext(ctx, "PRAGMA page_count").Scan(&rep.PageCount)
	_ = s.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize)
	rep.SizeMB = float64(rep.PageCount*pageSize) / (1024 * 1024)

	return rep, nil
}

func (s *Store) CheckDatabaseIntegrity(ctx context.Context) (bool, []string, error) {
	report, err := s.DatabaseIntegrityReport(ctx)
	if err != nil {
		return false, nil, err
	}
	return report.Healthy, report.QuickCheck, nil
}

func (s *Store) DatabaseIntegrityReport(ctx context.Context) (DatabaseIntegrityReport, error) {
	lines, err := s.quickCheckLines(ctx)
	if err != nil {
		return DatabaseIntegrityReport{}, err
	}
	if !quickCheckOK(lines) {
		snapshotLines, snapshotErr := s.quickCheckConsistentSnapshot(ctx)
		if snapshotErr == nil && quickCheckOK(snapshotLines) {
			log.Warn().
				Strs("live_quick_check", lines).
				Msg("database live quick_check failed but consistent snapshot verified; treating as transient live FTS/WAL check")
			lines = snapshotLines
		} else if snapshotErr != nil {
			log.Debug().
				Err(snapshotErr).
				Strs("live_quick_check", lines).
				Msg("database snapshot quick_check confirmation failed; preserving live quick_check result")
		}
	}
	return DatabaseIntegrityReport{
		Healthy:    quickCheckOK(lines),
		QuickCheck: lines,
	}, nil
}

func (s *Store) quickCheckConsistentSnapshot(ctx context.Context) ([]string, error) {
	return s.consistentSnapshotCheck(ctx, `PRAGMA quick_check`)
}

// consistentSnapshotCheck creates a VACUUM INTO snapshot (a consistent
// point-in-time copy unaffected by concurrent writers) and runs the given
// integrity pragma against it. This is how a transient live FTS/WAL read race on
// the primary connection (e.g. a `mechanic repair` run sharing the DB with a live
// daemon) is disambiguated from real corruption.
func (s *Store) consistentSnapshotCheck(ctx context.Context, pragma string) ([]string, error) {
	if s.dbPath == "" || s.dbPath == ":memory:" || s.dbPath == "file::memory:" {
		return nil, fmt.Errorf("consistent snapshot unavailable for in-memory database")
	}
	tmpDir, err := os.MkdirTemp("", "roboticus-integrity-snapshot-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	snapshotPath := filepath.Join(tmpDir, "state.db")
	if _, err := s.writeDB.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		log.Debug().Err(err).Msg("database integrity snapshot: passive WAL checkpoint skipped")
	}
	if _, err := s.readDB.ExecContext(ctx, `VACUUM INTO `+sqliteStringLiteral(snapshotPath)); err != nil {
		return nil, fmt.Errorf("create integrity snapshot: %w", err)
	}
	return pragmaCheckDatabaseFile(ctx, snapshotPath, pragma)
}

func (s *Store) CreateVerifiedDatabaseBackup(
	ctx context.Context,
	dir string,
	retentionDays int,
	maxCount int,
	reason string,
) (string, error) {
	report, err := s.CreateVerifiedBackup(ctx, DatabaseBackupOptions{
		Directory:     dir,
		RetentionDays: retentionDays,
		MaxCount:      maxCount,
		Reason:        reason,
	})
	if err != nil {
		return "", err
	}
	return report.Path, nil
}

func (s *Store) CreateVerifiedBackup(ctx context.Context, opts DatabaseBackupOptions) (DatabaseBackupReport, error) {
	if s.dbPath == "" || s.dbPath == ":memory:" || s.dbPath == "file::memory:" {
		return DatabaseBackupReport{}, nil
	}
	if report, err := s.DatabaseIntegrityReport(ctx); err != nil {
		return DatabaseBackupReport{}, err
	} else if !report.Healthy {
		return DatabaseBackupReport{}, fmt.Errorf("refusing to snapshot unhealthy database: %s", strings.Join(report.QuickCheck, " | "))
	}

	backupDir := strings.TrimSpace(opts.Directory)
	if backupDir == "" {
		backupDir = filepath.Join(filepath.Dir(s.dbPath), "backups", "database")
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return DatabaseBackupReport{}, fmt.Errorf("create database backup directory: %w", err)
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	base := filepath.Base(s.dbPath)
	backupPath := filepath.Join(backupDir, fmt.Sprintf("%s.backup.%s.db", base, stamp))

	if _, err := s.writeDB.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		log.Debug().Err(err).Msg("database backup: passive WAL checkpoint skipped")
	}
	if _, err := s.readDB.ExecContext(ctx, `VACUUM INTO `+sqliteStringLiteral(backupPath)); err != nil {
		_ = os.Remove(backupPath)
		return DatabaseBackupReport{}, fmt.Errorf("create database snapshot: %w", err)
	}
	if err := os.Chmod(backupPath, 0o600); err != nil {
		log.Warn().Err(err).Str("path", backupPath).Msg("could not tighten database backup permissions")
	}

	lines, err := quickCheckDatabaseFile(ctx, backupPath)
	if err != nil {
		_ = os.Remove(backupPath)
		return DatabaseBackupReport{}, fmt.Errorf("verify database backup: %w", err)
	}
	if !quickCheckOK(lines) {
		quarantinePath := backupPath + ".failed"
		_ = os.Rename(backupPath, quarantinePath)
		return DatabaseBackupReport{}, fmt.Errorf("database backup verification failed: %s", strings.Join(lines, " | "))
	}

	pruneDatabaseBackups(backupDir, base+".backup.", opts.RetentionDays, opts.MaxCount)
	log.Info().
		Str("path", backupPath).
		Str("reason", strings.TrimSpace(opts.Reason)).
		Msg("verified database backup created")
	return DatabaseBackupReport{Path: backupPath, Verified: true, QuickCheck: lines}, nil
}

func quickCheckDatabaseFile(ctx context.Context, path string) ([]string, error) {
	return pragmaCheckDatabaseFile(ctx, path, `PRAGMA quick_check`)
}

// pragmaCheckDatabaseFile opens a standalone DB file read-only and returns the
// rows of an integrity pragma (quick_check or the deep integrity_check). Used to
// re-verify a consistent VACUUM INTO snapshot.
func pragmaCheckDatabaseFile(ctx context.Context, path, pragma string) ([]string, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, pragma)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("%s returned no rows", pragma)
	}
	return lines, nil
}

func quickCheckOK(lines []string) bool {
	return len(lines) == 1 && strings.EqualFold(strings.TrimSpace(lines[0]), "ok")
}

// DeepIntegrityReport is the result of the post-repair deep integrity recheck.
type DeepIntegrityReport struct {
	Healthy   bool     // true when the (disambiguated) integrity_check is clean
	Lines     []string // full integrity_check output (all rows, not just the first)
	Transient bool     // live check failed but a consistent snapshot was clean (a live FTS/WAL race, not corruption)
}

// DeepIntegrityRecheck runs the full PRAGMA integrity_check (which, unlike
// quick_check, verifies fts5 index checksums) and disambiguates a transient live
// FTS/WAL read race from real corruption: if the live check fails but a
// consistent VACUUM INTO snapshot is clean, the live failure is a concurrent-read
// artifact (e.g. a mechanic run sharing the DB with a live daemon), not damage.
// This is the deep analogue of DatabaseIntegrityReport's snapshot disambiguation,
// and it reads every result row so multi-line corruption is not truncated.
func (s *Store) DeepIntegrityRecheck(ctx context.Context) (DeepIntegrityReport, error) {
	live, err := s.integrityPragmaLines(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return DeepIntegrityReport{}, err
	}
	if quickCheckOK(live) {
		return DeepIntegrityReport{Healthy: true, Lines: live}, nil
	}
	snap, snapErr := s.consistentSnapshotCheck(ctx, `PRAGMA integrity_check`)
	if snapErr == nil && quickCheckOK(snap) {
		log.Warn().
			Strs("live_integrity_check", live).
			Msg("database live integrity_check failed but consistent snapshot verified; treating as transient live FTS/WAL read race")
		return DeepIntegrityReport{Healthy: true, Lines: snap, Transient: true}, nil
	}
	if snapErr != nil {
		log.Debug().
			Err(snapErr).
			Strs("live_integrity_check", live).
			Msg("database snapshot integrity confirmation failed; preserving live integrity_check result")
	}
	return DeepIntegrityReport{Healthy: false, Lines: live}, nil
}

func sqliteStringLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func pruneDatabaseBackups(dir, prefix string, retentionDays, maxCount int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var backups []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".db") {
			continue
		}
		backups = append(backups, filepath.Join(dir, name))
	}
	sort.Strings(backups)
	if retentionDays > 0 {
		cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour)
		kept := backups[:0]
		for _, path := range backups {
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				_ = os.Remove(path)
				continue
			}
			kept = append(kept, path)
		}
		backups = kept
	}
	if maxCount > 0 && len(backups) > maxCount {
		for _, path := range backups[:len(backups)-maxCount] {
			_ = os.Remove(path)
		}
	}
}
