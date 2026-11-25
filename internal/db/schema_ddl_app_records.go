// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLAppRecords is the baseline DDL for app_records (KOP-289). It mirrors
// migrations/107_app_records.sql, which carries the rationale.
const schemaDDLAppRecords = `
CREATE TABLE IF NOT EXISTS app_records (
    app_id      TEXT NOT NULL,
    kind        TEXT NOT NULL,
    record_id   TEXT NOT NULL,
    body        TEXT NOT NULL CHECK(json_valid(body)),
    status      TEXT NOT NULL,
    author      TEXT NOT NULL,
    project_id  TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at  TEXT NOT NULL DEFAULT (datetime('now')),
    redacted_at TEXT,
    redacted_by TEXT,
    PRIMARY KEY (app_id, kind, record_id)
);
CREATE INDEX IF NOT EXISTS idx_app_records_kind   ON app_records(app_id, kind, created_at);
CREATE INDEX IF NOT EXISTS idx_app_records_status ON app_records(app_id, status, created_at);
`
