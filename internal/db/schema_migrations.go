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

// runMigrations applies any SQL migration files with version numbers greater
// than the current schema version.
func (s *Store) runMigrations() error {
	var currentVersion int
	err := s.writeDB.QueryRow("SELECT MAX(version) FROM schema_version").Scan(&currentVersion)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "failed to read schema version", err)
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

		if ver <= currentVersion {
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
		//   MAX(version) read and our Exec. Two daemons on one fresh state.db, or a CLI command
		//   racing a starting daemon: both read the same version, both proceed, and the loser used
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
		if migrationAlreadyApplied(err) {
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
func migrationAlreadyApplied(err error) bool {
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
	return false
}
