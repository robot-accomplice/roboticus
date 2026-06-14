package db

import (
	"embed"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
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
