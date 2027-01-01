package db

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// ErrNewerDatabaseSchema is returned when an older binary opens a database whose
// highest recorded schema_version exceeds the binary's highest embedded migration.
var ErrNewerDatabaseSchema = errors.New("database schema is newer than this binary")

var allowNewerSchemaOverride atomic.Bool

// SetAllowNewerSchema controls the process-wide --allow-newer-schema override.
func SetAllowNewerSchema(allow bool) {
	allowNewerSchemaOverride.Store(allow)
}

func allowNewerSchema() bool {
	if allowNewerSchemaOverride.Load() {
		return true
	}
	v := strings.TrimSpace(strings.ToLower(os.Getenv("ROBOTICUS_ALLOW_NEWER_SCHEMA")))
	return v == "1" || v == "true" || v == "yes"
}

// MaxEmbeddedSchemaVersion returns the highest migration version known to this binary.
func MaxEmbeddedSchemaVersion() int {
	files, err := migrationSet(migrationsFS)
	if err != nil {
		return embeddedSchemaVersion
	}
	return maxMigrationVersion(files)
}

func maxMigrationVersion(files []migrationFile) int {
	maxVer := embeddedSchemaVersion
	for _, f := range files {
		if f.ver > maxVer {
			maxVer = f.ver
		}
	}
	return maxVer
}

// CurrentSchemaVersion returns the highest version recorded in schema_version.
func (s *Store) CurrentSchemaVersion() (int, error) {
	applied, _, err := s.appliedMigrations()
	if err != nil {
		return 0, err
	}
	maxVer := 0
	for ver := range applied {
		if ver > maxVer {
			maxVer = ver
		}
	}
	return maxVer, nil
}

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
	return s.runMigrationsFrom(migrationsFS)
}

func (s *Store) runMigrationsFrom(fsys fs.FS) error {
	files, err := migrationSet(fsys)
	if err != nil {
		return err
	}
	if err := s.ensureUniqueSchemaVersion(); err != nil {
		return err
	}
	applied, baseline, err := s.appliedMigrations()
	if err != nil {
		return err
	}

	maxEmbedded := maxMigrationVersion(files)
	maxApplied := 0
	for ver := range applied {
		if ver > maxApplied {
			maxApplied = ver
		}
	}
	if maxApplied > maxEmbedded && !allowNewerSchema() {
		return fmt.Errorf(
			"%w: database schema version %d is newer than this binary's highest migration %d (pass --allow-newer-schema or ROBOTICUS_ALLOW_NEWER_SCHEMA=1 to override)",
			ErrNewerDatabaseSchema, maxApplied, maxEmbedded,
		)
	}
	if maxApplied > maxEmbedded {
		log.Warn().
			Int("database_schema_version", maxApplied).
			Int("binary_schema_version", maxEmbedded).
			Msg("opening newer database schema because --allow-newer-schema override is set")
	}

	for _, f := range files {
		// At or below the baseline the migration is already in the initial schema, so it has no
		// row of its own and must not run. Above it, only a recorded version is skipped.
		if f.ver <= baseline || applied[f.ver] {
			continue
		}

		data, err := fs.ReadFile(fsys, "migrations/"+f.name)
		if err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to read migration %s", f.name), err)
		}

		if err := s.applyMigration(f.name, f.ver, string(data)); err != nil {
			return err
		}

		log.Info().Str("file", f.name).Int("version", f.ver).Msg("applied migration")
	}

	return nil
}

type migrationFile struct {
	name string
	ver  int
}

// migrationSet lists the migration files in name order, with the version each file name starts
// with ("003_context_checkpoint.sql" is 3). Two files with one version is a build mistake: the
// applied set is read once, so on a database that recorded the number the second file never runs.
// That stops the boot and names both files (KOP-378).
func migrationSet(fsys fs.FS) ([]migrationFile, error) {
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		// No migrations directory embedded — nothing to apply.
		return nil, nil
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	var files []migrationFile
	seen := map[int]string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		parts := strings.SplitN(name, "_", 2)
		if len(parts) < 2 {
			continue
		}
		ver, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		if prev, ok := seen[ver]; ok {
			return nil, core.NewError(core.ErrDatabase,
				fmt.Sprintf("migrations %s and %s both claim version %d: renumber one of them", prev, name, ver))
		}
		seen[ver] = name
		files = append(files, migrationFile{name: name, ver: ver})
	}
	return files, nil
}

// schemaVersionUniqueIndex makes a version recordable once. schema_version had no constraint, so
// INSERT OR IGNORE ignored nothing and a version could be recorded more than once (KOP-371).
const schemaVersionUniqueIndex = "idx_schema_version_version"

// ensureUniqueSchemaVersion removes duplicate version rows and adds the unique index, before any
// migration runs. It is code, not a migration, because a migration numbered N cannot protect the
// migrations below N that a fresh database applies first. A database that booted before this fix
// can hold duplicates, so they go first; the oldest row of each version stays. Both steps are
// idempotent.
func (s *Store) ensureUniqueSchemaVersion() error {
	tx, err := s.writeDB.Begin()
	if err != nil {
		return core.WrapError(core.ErrDatabase, "schema_version dedupe: begin tx", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit

	res, err := tx.Exec(`DELETE FROM schema_version
		WHERE rowid NOT IN (SELECT MIN(rowid) FROM schema_version GROUP BY version)`)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "schema_version dedupe", err)
	}
	if _, err := tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS " + schemaVersionUniqueIndex + " ON schema_version(version)"); err != nil {
		return core.WrapError(core.ErrDatabase, "schema_version unique index", err)
	}
	if err := tx.Commit(); err != nil {
		return core.WrapError(core.ErrDatabase, "schema_version dedupe: commit", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		log.Warn().Int64("rows", n).Msg("removed duplicate schema_version rows")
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

	res, err := tx.Exec("INSERT OR IGNORE INTO schema_version (version) VALUES (?)", ver)
	if err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to record migration %d", ver), err)
	}
	recorded, err := res.RowsAffected()
	if err != nil {
		return core.WrapError(core.ErrDatabase, fmt.Sprintf("migration %s: check version", name), err)
	}
	if recorded == 0 {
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
