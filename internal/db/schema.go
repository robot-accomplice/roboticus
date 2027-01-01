// Package db provides the SQLite database layer.
//
// Schema management follows a two-phase model:
//  1. Baseline DDL (schemaDDL constant below): CREATE TABLE IF NOT EXISTS statements
//     that establish the initial schema for fresh installs. This is "version 0".
//  2. Numbered migrations (internal/db/migrations/*.sql): ALTER TABLE, CREATE INDEX,
//     and other incremental changes applied on top of the baseline.
//
// Rules for contributors:
//   - A fresh install applies the baseline DDL and then EVERY migration, so each
//     migration must succeed on a database the baseline just created
//   - To add a NEW table: add it to schemaDDL AND create a migration for existing installs
//   - To add a column: create a numbered migration. Adding the column to the baseline
//     too is allowed: applyMigration forgives "duplicate column name" (e.g. migration 192)
//   - To drop or rename a column: create a numbered migration only. The baseline keeps
//     the old column, or the migration fails on a fresh install (e.g. migration 193)
//   - Migration filenames: NNN_description.sql (e.g., 040_add_foo_index.sql)
//   - Migrations are embedded via go:embed and applied in filename order
//   - ensureOptionalColumns handles backward-compatible column additions
package db

import (
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// optionalColumn describes a column that may be missing from older databases.
type optionalColumn struct {
	Table   string
	Column  string
	ColType string
	Default string
}

// optionalNullableColumn describes a nullable column that may be missing from older databases.
type optionalNullableColumn struct {
	Table   string
	Column  string
	ColType string
}

// ensureOptionalColumns checks for columns that may be missing from older installs
// and adds them if needed. Uses PRAGMA table_info to detect column existence.
func (s *Store) ensureOptionalColumns() error {
	if err := s.ensureExerciseResultsTable(); err != nil {
		return err
	}
	if err := s.reconcileCronRunsColumns(); err != nil {
		return err
	}

	// Columns with NOT NULL DEFAULT constraints.
	columns := []optionalColumn{
		{Table: tableEpisodicMemory, Column: "memory_state", ColType: "TEXT", Default: "'active'"},
		{Table: tableSemanticMemory, Column: "memory_state", ColType: "TEXT", Default: "'active'"},
		{Table: tablePipelineTraces, Column: "session_id", ColType: "TEXT", Default: "''"},
		{Table: "sessions", Column: "non_interactive", ColType: "INTEGER", Default: "0"},
		{Table: "skills", Column: "usage_count", ColType: "INTEGER", Default: "0"},
		{Table: "hippocampus", Column: "access_level", ColType: "TEXT", Default: "'internal'"},
		{Table: "hippocampus", Column: "row_count", ColType: "INTEGER", Default: "0"},
		{Table: "cron_jobs", Column: "retry_count", ColType: "INTEGER", Default: "0"},
		{Table: "cron_jobs", Column: "max_retries", ColType: "INTEGER", Default: "3"},
		{Table: "cron_jobs", Column: "retry_delay_ms", ColType: "INTEGER", Default: "60000"},
		{Table: "task_events", Column: "payload_json", ColType: "TEXT", Default: "'{}'"},
		{Table: "agency_decisions", Column: "basis_json", ColType: "TEXT", Default: "'{}'"},
		{Table: tableTurnDiagnostics, Column: "replay_suppression_count", ColType: "INTEGER", Default: "0"},
		// treasury_state was introduced before the current full shape was stabilized.
		// Older installs can carry a partial table forward while schema_version still
		// reports current enough to skip the original CREATE TABLE migration.
		{Table: "treasury_state", Column: "atoken_balance", ColType: "REAL", Default: "0.0"},
		{Table: "treasury_state", Column: "survival_tier", ColType: "TEXT", Default: "'Normal'"},
		// installed_themes columns for older DBs that created the table without them.
		{Table: "installed_themes", Column: "name", ColType: "TEXT", Default: "''"},
		{Table: "installed_themes", Column: "source", ColType: "TEXT", Default: "'catalog'"},
		{Table: "installed_themes", Column: "version", ColType: "TEXT", Default: "'1.0.0'"},
		{Table: "installed_themes", Column: "active", ColType: "INTEGER", Default: "0"},
		{Table: "installed_themes", Column: "content", ColType: "TEXT", Default: "'{}'"},
	}

	for _, col := range columns {
		exists, err := s.columnExists(col.Table, col.Column)
		if err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to check column %s.%s", col.Table, col.Column), err)
		}
		if exists {
			continue
		}
		alter := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s NOT NULL DEFAULT %s",
			col.Table, col.Column, col.ColType, col.Default)
		if _, err := s.writeDB.Exec(alter); err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to add column %s.%s", col.Table, col.Column), err)
		}
		log.Info().Str("table", col.Table).Str("column", col.Column).Msg("added optional column")
	}

	// Nullable columns (no NOT NULL constraint).
	nullableColumns := []optionalNullableColumn{
		{Table: "cron_runs", Column: "output_text", ColType: "TEXT"},
		{Table: tableSessionMessages, Column: "topic_tag", ColType: "TEXT"},
		{Table: tableSessionMessages, Column: "content_parts_json", ColType: "TEXT"},
		{Table: tableEpisodicMemory, Column: "owner_id", ColType: "TEXT"},
		{Table: tableEpisodicMemory, Column: "content_json", ColType: "TEXT"},
		{Table: "skills", Column: "last_used_at", ColType: "TEXT"},
		{Table: tableApprovalRequests, Column: "turn_id", ColType: "TEXT"},
		{Table: "sub_agents", Column: "last_used_at", ColType: "TEXT"},
		{Table: tablePipelineTraces, Column: "react_trace_json", ColType: "TEXT"},
		{Table: tablePipelineTraces, Column: "inference_params_json", ColType: "TEXT"},
		{Table: "memory_index", Column: "last_verified", ColType: "TEXT"},
		{Table: "treasury_state", Column: "last_deposit_at", ColType: "TEXT"},
		{Table: "treasury_state", Column: "last_withdrawal_at", ColType: "TEXT"},
		{Table: "treasury_state", Column: "updated_at", ColType: "TEXT"},
		{Table: "baseline_runs", Column: "start_resources_json", ColType: "TEXT"},
		{Table: "baseline_runs", Column: "end_resources_json", ColType: "TEXT"},
		{Table: "baseline_runs", Column: "start_model_states_json", ColType: "TEXT"},
		{Table: "baseline_runs", Column: "end_model_states_json", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "resource_start_json", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "resource_end_json", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "turn_id", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "phase_timings_json", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "artifact_evidence_json", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "result_class", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "model_state_start_json", ColType: "TEXT"},
		{Table: tableExerciseResults, Column: "model_state_end_json", ColType: "TEXT"},
		{Table: tableTurnDiagnostics, Column: "resource_snapshot_json", ColType: "TEXT"},
		{Table: tableTurnDiagnostics, Column: "request_messages_json", ColType: "TEXT"},
		{Table: tableTurnDiagnostics, Column: "request_tool_schema_tokens", ColType: "INTEGER NOT NULL DEFAULT 0"},
		{Table: tableTurnDiagnostics, Column: "request_assembled_tokens", ColType: "INTEGER NOT NULL DEFAULT 0"},
		{Table: tableTurnDiagnostics, Column: "request_tool_schemas_json", ColType: "TEXT"},
		{Table: tableTurnDiagnostics, Column: "provider_rate_limit_json", ColType: "TEXT"},
		{Table: "cron_jobs", Column: "delivery_recipient", ColType: "TEXT"},
	}

	for _, col := range nullableColumns {
		exists, err := s.columnExists(col.Table, col.Column)
		if err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to check column %s.%s", col.Table, col.Column), err)
		}
		if exists {
			continue
		}
		alter := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s",
			col.Table, col.Column, col.ColType)
		if _, err := s.writeDB.Exec(alter); err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to add column %s.%s", col.Table, col.Column), err)
		}
		log.Info().Str("table", col.Table).Str("column", col.Column).Msg("added optional column")
	}

	if err := s.ensureTaskEventsEventTypeConstraintRemoved(); err != nil {
		return err
	}

	return nil
}

func (s *Store) ensureExerciseResultsTable() error {
	_, err := s.writeDB.Exec(`
CREATE TABLE IF NOT EXISTS exercise_results (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL,
    model TEXT NOT NULL,
    intent_class TEXT NOT NULL,
    complexity TEXT NOT NULL,
    prompt TEXT NOT NULL,
    content TEXT,
    quality REAL NOT NULL DEFAULT 0.0,
    latency_ms INTEGER NOT NULL DEFAULT 0,
    passed INTEGER NOT NULL DEFAULT 0,
    error_msg TEXT,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_exercise_results_model ON exercise_results(model);
CREATE INDEX IF NOT EXISTS idx_exercise_results_run ON exercise_results(run_id);
`)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "failed to ensure exercise_results table", err)
	}
	return nil
}

func (s *Store) ensureTaskEventsEventTypeConstraintRemoved() error {
	var ddl string
	err := s.writeDB.QueryRow(`SELECT COALESCE(sql, '') FROM sqlite_master WHERE type = 'table' AND name = 'task_events'`).Scan(&ddl)
	if err != nil {
		return err
	}
	normalized := strings.ToLower(ddl)
	if !strings.Contains(normalized, "event_type") || !strings.Contains(normalized, " in ") {
		return nil
	}

	tx, err := s.writeDB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmts := []string{
		`ALTER TABLE task_events RENAME TO task_events_legacy_repair`,
		`DROP INDEX IF EXISTS idx_task_events_task_id`,
		`DROP INDEX IF EXISTS idx_task_events_parent`,
		`DROP INDEX IF EXISTS idx_task_events_assigned_to`,
		`DROP INDEX IF EXISTS idx_task_events_created`,
		`DROP INDEX IF EXISTS idx_task_events_type`,
		`CREATE TABLE task_events (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			parent_task_id TEXT,
			assigned_to TEXT,
			event_type TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`INSERT INTO task_events (id, task_id, parent_task_id, assigned_to, event_type, payload_json, created_at)
		 SELECT id, task_id, parent_task_id, assigned_to, event_type, COALESCE(payload_json, '{}'), created_at
		   FROM task_events_legacy_repair`,
		`DROP TABLE task_events_legacy_repair`,
		`CREATE INDEX IF NOT EXISTS idx_task_events_task_id ON task_events(task_id)`,
		`CREATE INDEX IF NOT EXISTS idx_task_events_parent ON task_events(parent_task_id)`,
		`CREATE INDEX IF NOT EXISTS idx_task_events_assigned_to ON task_events(assigned_to)`,
		`CREATE INDEX IF NOT EXISTS idx_task_events_created ON task_events(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_task_events_type ON task_events(event_type)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Info().Str("table", "task_events").Msg("removed legacy event_type constraint")
	return nil
}

// columnExists returns true if the given column exists on the table.
// reconcileCronRunsColumns converges legacy cron_runs columns (error, created_at)
// to the canonical names (error_msg, timestamp) that CronWorker.recordRun writes.
// Idempotent: a no-op on fresh/already-converged installs. Runs every startup via
// ensureOptionalColumns so a starved-then-revived scheduler records run history
// instead of failing every insert as a swallowed warning.
func (s *Store) reconcileCronRunsColumns() error {
	renames := []struct{ from, to string }{
		{from: "error", to: "error_msg"},
		{from: "created_at", to: "timestamp"},
	}
	for _, r := range renames {
		hasLegacy, err := s.columnExists("cron_runs", r.from)
		if err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("check cron_runs.%s", r.from), err)
		}
		hasCanonical, err := s.columnExists("cron_runs", r.to)
		if err != nil {
			return core.WrapError(core.ErrDatabase, fmt.Sprintf("check cron_runs.%s", r.to), err)
		}
		if !hasLegacy || hasCanonical {
			continue // already canonical, or nothing to rename
		}
		if _, err := s.writeDB.Exec(fmt.Sprintf(
			"ALTER TABLE cron_runs RENAME COLUMN %s TO %s", r.from, r.to)); err != nil {
			return core.WrapError(core.ErrDatabase,
				fmt.Sprintf("rename cron_runs.%s to %s", r.from, r.to), err)
		}
		log.Info().Str("table", "cron_runs").Str("from", r.from).Str("to", r.to).Msg("converged legacy column")
	}
	return nil
}

func (s *Store) columnExists(table, column string) (bool, error) {
	rows, err := s.writeDB.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dfltValue *string
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// initSchema creates the base schema and seeds the version if this is a fresh database.
func (s *Store) initSchema() error {
	_, err := s.writeDB.Exec(schemaDDL + schemaDDLAppRecords + schemaDDLAppAutonomy + schemaDDLOutboundWrites + schemaDDLServiceRequestEvents + schemaDDLMailMessages + schemaDDLSkillCLIGrants + schemaDDLApprovalRefusals + schemaDDLMemoryReview + schemaDDLSeedPacks + schemaDDLInspiration + schemaDDLAgencyBounds)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "schema init failed", err)
	}

	var count int
	err = s.writeDB.QueryRow("SELECT COUNT(*) FROM schema_version").Scan(&count)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "failed to check schema_version", err)
	}

	if count == 0 {
		_, err = s.writeDB.Exec("INSERT INTO schema_version (version) VALUES (?)", embeddedSchemaVersion)
		if err != nil {
			return core.WrapError(core.ErrDatabase, "failed to seed schema_version", err)
		}
		log.Info().Int("version", embeddedSchemaVersion).Msg("schema initialized")
	}

	return nil
}
