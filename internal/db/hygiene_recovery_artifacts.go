// hygiene_recovery_artifacts.go — Mechanic DB-hygiene GAP 1 (v1.3.0).
//
// repairRecoveryArtifactTables removes `sqlite3 .recover` residue: tables left
// behind by the Apr/May 2026 corruption recovery (lost_and_found,
// lost_and_found_0, …) holding orphaned-page dumps. Detection is by COLUMN
// SIGNATURE only — never table name, never "unregistered" (GAP 5
// reconcileSchemaRegistry registers EVERY sqlite_master table as system-owned
// before this pass runs, so registry membership is not a discriminator).
//
// Each matched table is EXPORTED to a reversible artifact file before it is
// dropped (export-first): if the export fails the table is left in place. After
// a successful export the table is dropped and its now-stale hippocampus entry
// removed. A report-only mode detects + counts without exporting or dropping.

package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	// recoveryArtifactQuarantineSubdir is the directory (sibling to the DB file)
	// where dropped recovery-artifact tables are exported before deletion.
	recoveryArtifactQuarantineSubdir = "mechanic-quarantine"

	// recoveryArtifactMinCColumns is the minimum number of cN columns (c0, c1, …)
	// a table must carry, ON TOP OF rootpgno+pgno+nfield, to be treated as
	// `.recover` residue. Three marker columns plus a run of generic cN payload
	// columns is a shape no hand-authored application table has.
	recoveryArtifactMinCColumns = 2

	recoveryArtifactTimestampFormat = "20060102T150405Z"
)

// repairRecoveryArtifactTables detects `.recover` residue tables by their column
// signature, exports each to a reversible artifact file, then drops it and
// removes its hippocampus entry. When dryRun is true it detects and counts but
// performs no export/drop. Returns (tables acted on, rows exported/counted).
func (s *Store) repairRecoveryArtifactTables(ctx context.Context, dryRun bool, now time.Time) (tablesDropped, rowsExported int64, err error) {
	tables, err := s.collectUserTableNames(ctx)
	if err != nil {
		return 0, 0, err
	}

	for _, table := range tables {
		columns, colErr := s.tableColumnNames(ctx, table)
		if colErr != nil {
			return tablesDropped, rowsExported, colErr
		}
		if !matchesRecoveryArtifactSignature(columns) {
			continue
		}
		// Defensive: the table name came from sqlite_master, but we interpolate it
		// into DROP/SELECT, so validate before any identifier interpolation.
		if vErr := validateSQLIdentifier(table); vErr != nil {
			log.Warn().Str("table", table).Err(vErr).
				Msg("mechanic: recovery-artifact candidate has an unsafe identifier; skipping")
			continue
		}

		count, cntErr := s.tableRowCount(ctx, table)
		if cntErr != nil {
			return tablesDropped, rowsExported, cntErr
		}

		if dryRun {
			tablesDropped++
			rowsExported += count
			log.Info().Str("table", table).Int64("rows", count).
				Msg("mechanic: recovery-artifact table detected (report-only; not dropped)")
			continue
		}

		// Export-first: the artifact file MUST be written before the DROP so the
		// removal is reversible. If export fails, do not drop — surface the error.
		artifactPath, exported, expErr := s.exportRecoveryArtifactTable(ctx, table, count, now)
		if expErr != nil {
			return tablesDropped, rowsExported, fmt.Errorf("export recovery-artifact table %q: %w", table, expErr)
		}

		if _, dErr := s.ExecContext(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS "%s"`, table)); dErr != nil {
			return tablesDropped, rowsExported, fmt.Errorf("drop recovery-artifact table %q: %w", table, dErr)
		}
		if _, hErr := s.ExecContext(ctx, `DELETE FROM hippocampus WHERE table_name = ?`, table); hErr != nil {
			return tablesDropped, rowsExported, fmt.Errorf("remove hippocampus entry for %q: %w", table, hErr)
		}

		tablesDropped++
		rowsExported += exported
		log.Info().
			Str("table", table).
			Int64("rows_exported", exported).
			Str("artifact", artifactPath).
			Msg("mechanic: recovery-artifact table exported and dropped")
	}

	return tablesDropped, rowsExported, nil
}

// matchesRecoveryArtifactSignature reports whether a column set is the exact
// `sqlite3 .recover` shape: the marker columns rootpgno AND pgno AND nfield, plus
// a run of at least recoveryArtifactMinCColumns generic cN columns (c0, c1, …).
// All three markers are required, so a real table that merely reuses one of these
// names (e.g. an "id" plus a stray "pgno") can never match.
func matchesRecoveryArtifactSignature(columns []string) bool {
	set := make(map[string]struct{}, len(columns))
	for _, c := range columns {
		set[c] = struct{}{}
	}
	for _, marker := range []string{"rootpgno", "pgno", "nfield"} {
		if _, ok := set[marker]; !ok {
			return false
		}
	}
	// Count a contiguous run of cN columns starting at c0.
	run := 0
	for {
		if _, ok := set[fmt.Sprintf("c%d", run)]; !ok {
			break
		}
		run++
	}
	return run >= recoveryArtifactMinCColumns
}

// exportRecoveryArtifactTable dumps a table to a self-describing JSON Lines file
// under the quarantine subdir: line 1 is a header (table, schema, row_count,
// exported_at), each subsequent line is one row object. Returns the artifact
// path and the number of rows written.
func (s *Store) exportRecoveryArtifactTable(ctx context.Context, table string, declaredCount int64, now time.Time) (string, int64, error) {
	dir, err := s.recoveryArtifactDir()
	if err != nil {
		return "", 0, err
	}
	if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
		return "", 0, mkErr
	}

	schema, err := s.tableCreateSQL(ctx, table)
	if err != nil {
		return "", 0, err
	}

	path := filepath.Join(dir, fmt.Sprintf("%s-%s.jsonl", table, now.UTC().Format(recoveryArtifactTimestampFormat)))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()

	enc := json.NewEncoder(f)
	header := map[string]any{
		"table":       table,
		"schema":      schema,
		"row_count":   declaredCount,
		"exported_at": now.UTC().Format(time.RFC3339),
	}
	if err := enc.Encode(header); err != nil {
		return "", 0, err
	}

	written, err := s.streamTableRowsAsJSONL(ctx, table, enc)
	if err != nil {
		return "", 0, err
	}
	if err := f.Sync(); err != nil {
		return "", 0, err
	}
	return path, written, nil
}

// streamTableRowsAsJSONL encodes every row of a table as one JSON object per line.
func (s *Store) streamTableRowsAsJSONL(ctx context.Context, table string, enc *json.Encoder) (int64, error) {
	rows, err := s.QueryContext(ctx, fmt.Sprintf(`SELECT * FROM "%s"`, table))
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()

	columns, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	var written int64
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return written, err
		}
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			row[column] = normalizeSQLiteValue(values[i])
		}
		if err := enc.Encode(row); err != nil {
			return written, err
		}
		written++
	}
	return written, rows.Err()
}

// recoveryArtifactDir resolves the quarantine export directory (sibling to the
// DB file). In-memory databases have no on-disk home and cannot export.
func (s *Store) recoveryArtifactDir() (string, error) {
	if s.dbPath == "" || s.dbPath == ":memory:" || s.dbPath == "file::memory:" {
		return "", fmt.Errorf("recovery-artifact export unavailable for in-memory database")
	}
	return filepath.Join(filepath.Dir(s.dbPath), recoveryArtifactQuarantineSubdir), nil
}

// collectUserTableNames lists all user tables (excluding sqlite_* internals).
func (s *Store) collectUserTableNames(ctx context.Context) ([]string, error) {
	return s.collectRowIDs(ctx,
		`SELECT name FROM sqlite_master
		  WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		  ORDER BY name`)
}

// tableColumnNames returns a table's column names via PRAGMA table_info.
func (s *Store) tableColumnNames(ctx context.Context, table string) ([]string, error) {
	rows, err := s.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// tableRowCount returns COUNT(*) for a (validated) table.
func (s *Store) tableRowCount(ctx context.Context, table string) (int64, error) {
	var count int64
	err := s.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, table)).Scan(&count)
	return count, err
}

// tableCreateSQL returns the CREATE statement recorded in sqlite_master.
func (s *Store) tableCreateSQL(ctx context.Context, table string) (string, error) {
	var schema sql.NullString
	err := s.QueryRowContext(ctx,
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&schema)
	if err != nil {
		return "", err
	}
	return schema.String, nil
}
