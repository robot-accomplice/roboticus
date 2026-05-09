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
	if s.dbPath == "" || s.dbPath == ":memory:" || s.dbPath == "file::memory:" {
		return nil, fmt.Errorf("consistent snapshot unavailable for in-memory database")
	}
	tmpDir, err := os.MkdirTemp("", "roboticus-integrity-snapshot-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	snapshotPath := filepath.Join(tmpDir, "state.db")
	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		log.Debug().Err(err).Msg("database integrity snapshot: passive WAL checkpoint skipped")
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO `+sqliteStringLiteral(snapshotPath)); err != nil {
		return nil, fmt.Errorf("create integrity snapshot: %w", err)
	}
	return quickCheckDatabaseFile(ctx, snapshotPath)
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

	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		log.Debug().Err(err).Msg("database backup: passive WAL checkpoint skipped")
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO `+sqliteStringLiteral(backupPath)); err != nil {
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
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `PRAGMA quick_check`)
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
		return nil, fmt.Errorf("quick_check returned no rows")
	}
	return lines, nil
}

func quickCheckOK(lines []string) bool {
	return len(lines) == 1 && strings.EqualFold(strings.TrimSpace(lines[0]), "ok")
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
