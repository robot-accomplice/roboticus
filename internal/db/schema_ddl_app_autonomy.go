// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLAppAutonomy is the baseline DDL for the app autonomy tables (KOP-292). It mirrors
// migrations/109_app_autonomy.sql, which carries the rationale.
const schemaDDLAppAutonomy = `
CREATE TABLE IF NOT EXISTS app_action_autonomy (
    app_id      TEXT NOT NULL,
    action      TEXT NOT NULL,
    mode        TEXT NOT NULL CHECK(mode IN ('propose','shadow','auto')),
    count_epoch INTEGER NOT NULL DEFAULT 0,
    updated_at  TEXT NOT NULL DEFAULT (datetime('now')),
    updated_by  TEXT,
    PRIMARY KEY (app_id, action)
);
CREATE TABLE IF NOT EXISTS app_action_autonomy_history (
    id         TEXT PRIMARY KEY,
    app_id     TEXT NOT NULL,
    action     TEXT NOT NULL,
    old_mode   TEXT NOT NULL,
    new_mode   TEXT NOT NULL,
    changed_by TEXT NOT NULL,
    reason     TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_app_action_autonomy_history_action ON app_action_autonomy_history(app_id, action, created_at);
CREATE TABLE IF NOT EXISTS app_action_shadow_log (
    id         TEXT PRIMARY KEY,
    app_id     TEXT NOT NULL,
    action     TEXT NOT NULL,
    intended   TEXT NOT NULL CHECK(json_valid(intended)),
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_app_action_shadow_log_action ON app_action_shadow_log(app_id, action, created_at);
CREATE TABLE IF NOT EXISTS app_action_outcomes (
    id         TEXT PRIMARY KEY,
    app_id     TEXT NOT NULL,
    action     TEXT NOT NULL,
    mode       TEXT NOT NULL,
    outcome    TEXT NOT NULL CHECK(outcome IN ('approved','rejected','overridden')),
    epoch      INTEGER NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_app_action_outcomes_count ON app_action_outcomes(app_id, action, epoch, mode, outcome);
`
