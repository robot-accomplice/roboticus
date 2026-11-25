package db

import (
	"embed"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// runMigrations applies every embedded migration that this database has not
// recorded yet.
//
// It reads the SET of applied versions, not a MAX(version) high-water mark. The two agree only
// while version numbers arrive in order, and branches break that premise: each branch takes the
// next free number, the branches merge in review order rather than numeric order, and a
// high-water mark then skips every migration numbered below one already applied -- with no error,
// no log line and no record that anything was missed (KOP-330). A set says WHICH migrations ran
// rather than HOW FAR the runner got, so a late arrival is applied on the next start.
func (s *Store) runMigrations() error {
	applied, baseline, err := s.appliedMigrations()
	if err != nil {
		return err
	}

	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		// No migrations directory embedded — nothing to apply.
		return nil
	}

	// Sort by filename to ensure order.
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		// Extract version number from filename: "003_context_checkpoint.sql" → 3
		parts := strings.SplitN(name, "_", 2)
		if len(parts) < 2 {
			continue
		}
		ver, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}

		// At or below the baseline the migration is already in the initial schema, so it has no
		// row of its own and must not run. Above it, only a recorded version is skipped.
		if ver <= baseline || applied[ver] {
			continue
		}

		data, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to read migration %s", name), err)
		}

		if err := s.applyMigration(name, ver, string(data)); err != nil {
			return err
		}

		log.Info().Str("file", name).Int("version", ver).Msg("applied migration")
	}

	return nil
}

// appliedMigrations reads every version recorded in schema_version, and the baseline below which
// a migration file must not run.
//
// The baseline is the LOWEST recorded version. initSchema creates the whole initial schema in one
// statement and seeds exactly one row, embeddedSchemaVersion, to stand for every migration already
// folded into that schema. Those migrations have no rows of their own, so the applied set alone
// would re-run all of them on a fresh database. The lowest row is the seed on every database:
// migrations only ever add versions above it.
func (s *Store) appliedMigrations() (map[int]bool, int, error) {
	rows, err := s.writeDB.Query("SELECT version FROM schema_version")
	if err != nil {
		return nil, 0, core.WrapError(core.ErrDatabase, "failed to read schema version", err)
	}
	defer func() { _ = rows.Close() }()

	applied := map[int]bool{}
	baseline := 0
	for rows.Next() {
		var ver int
		if err := rows.Scan(&ver); err != nil {
			return nil, 0, core.WrapError(core.ErrDatabase, "failed to read schema version", err)
		}
		if len(applied) == 0 || ver < baseline {
			baseline = ver
		}
		applied[ver] = true
	}
	if err := rows.Err(); err != nil {
		return nil, 0, core.WrapError(core.ErrDatabase, "failed to read schema version", err)
	}
	if len(applied) == 0 {
		return nil, 0, core.NewError(core.ErrDatabase, "schema_version is empty: the initial schema was never seeded")
	}
	return applied, baseline, nil
}

// applyMigration runs one migration's SQL and records its version in a single
// transaction, so a crash between the two can never leave a migration applied
// but unrecorded (which would re-run it on the next start — unsafe for any
// non-idempotent migration).
//
// The version row is written FIRST. That write takes the database write lock,
// so from then on no other process can apply or record anything. If the
// version was already recorded when the lock came, another process won a
// first-run race and committed the whole file (KOP-114 (#348)): the exact
// proof is the version row, so this transaction rolls back and nothing runs.
//
// Then each statement runs on its own. A statement error is forgiven only when
// it names the object that same statement adds, creates or drops: that object
// is already in the schema, so the statement's change is proven present. Every
// other error stops startup (KOP-436). Forgiving a whole file on the first
// benign error, as before, recorded every later statement as applied when it
// never ran.
func (s *Store) applyMigration(name string, ver int, sql string) error {
	stmts, err := splitStatements(sql)
	if err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s: split", name), err)
	}
	tx, err := s.writeDB.Begin()
	if err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s: begin tx", name), err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit

	if _, err := tx.Exec("INSERT INTO schema_version (version) VALUES (?)", ver); err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to record migration %d", ver), err)
	}
	var rows int
	if err := tx.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version = ?", ver).Scan(&rows); err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s: check version", name), err)
	}
	if rows > 1 {
		log.Debug().Str("file", name).Int("version", ver).
			Msg("migration already recorded by another process; skipped")
		return nil
	}

	for i, stmt := range stmts {
		_, err := tx.Exec(stmt)
		if err == nil {
			continue
		}
		if !statementAlreadyApplied(stmt, err) {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s statement %d failed", name, i+1), err)
		}
		log.Debug().Str("file", name).Int("version", ver).Int("statement", i+1).Err(err).
			Msg("migration statement already applied; its object is in the schema")
	}
	if err := tx.Commit(); err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s: commit", name), err)
	}
	return nil
}
