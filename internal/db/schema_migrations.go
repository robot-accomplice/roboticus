package db

import (
	"embed"
	"fmt"
	"regexp"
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
func (s *Store) applyMigration(name string, ver int, sql string) error {
	tx, err := s.writeDB.Begin()
	if err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s: begin tx", name), err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit

	if _, err := tx.Exec(sql); err != nil {
		// The schema change is ALREADY PRESENT. Two ways that happens, and both mean the same
		// thing, so both are forgiven the same way:
		//
		//   "duplicate column name" -- ADD COLUMN is not idempotent in SQLite, so a re-applied
		//   migration (a schema_version rewind, a partially-recorded upgrade) reports it.
		//
		//   "table already exists"  -- ANOTHER PROCESS applied this migration between our
		//   applied-set read and our Exec. Two daemons on one fresh state.db, or a CLI command
		//   racing a starting daemon: both read the same set, both proceed, and the loser used
		//   to fail the whole boot on a table-creating migration (KOP-114 (#348)).
		//
		// Forgiving the race is correct rather than merely convenient BECAUSE each migration file
		// is atomic: the SQL and its version row commit together, so "the table exists" means the
		// winner committed the WHOLE file, not part of it. There is no half-applied state to
		// inherit. That is also why a lock is not needed here -- and an attempt at one deadlocked,
		// since writeDB is a single serialized connection and holding a transaction on it starves
		// the migrations that run inside.
		//
		// The version row uses INSERT OR IGNORE: the winner may have recorded it already, and a
		// duplicate must not turn a benign race into a boot failure.
		if migrationAlreadyApplied(err, sql) {
			_ = tx.Rollback()
			if _, e := s.writeDB.Exec("INSERT OR IGNORE INTO schema_version (version) VALUES (?)", ver); e != nil {
				return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to record migration %d", ver), e)
			}
			log.Debug().Str("file", name).Int("version", ver).
				Msg("migration schema change already present; recorded version (idempotent re-apply or concurrent first run)")
			return nil
		}
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s failed", name), err)
	}
	if _, err := tx.Exec("INSERT INTO schema_version (version) VALUES (?)", ver); err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to record migration %d", ver), err)
	}
	if err := tx.Commit(); err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s: commit", name), err)
	}
	return nil
}

// migrationAlreadyApplied reports whether a migration error means the schema change is already in
// place -- either a re-apply, or another process that won a first-run race.
//
// The set is deliberately narrow. Every other error is a real migration failure and must stop the
// boot: forgiving broadly would turn a genuinely broken migration into a silently skipped one, and
// the daemon would come up on a schema it does not have.
//
// DROP COLUMN is the mirror of ADD COLUMN: re-applied, it reports "no such column". That error is
// forgiven ONLY when it names the column this same file drops. A "no such column" for any other
// column is a broken migration (a typo, a wrong table) and stays fatal.
func migrationAlreadyApplied(err error, sql string) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, benign := range []string{
		"duplicate column name", // ADD COLUMN re-applied
		"already exists",        // CREATE TABLE/INDEX won by a concurrent process
	} {
		if strings.Contains(msg, benign) {
			return true
		}
	}
	for _, m := range dropColumnPattern.FindAllStringSubmatch(sql, -1) {
		col := strings.ToLower(m[1])
		if strings.Contains(msg, `no such column: "`+col+`"`) || strings.Contains(msg, "no such column: "+col) {
			return true
		}
	}
	return false
}

// dropColumnPattern captures the column name of each `DROP COLUMN <name>` in a migration file.
var dropColumnPattern = regexp.MustCompile(`(?i)\bDROP\s+COLUMN\s+"?(\w+)"?`)
