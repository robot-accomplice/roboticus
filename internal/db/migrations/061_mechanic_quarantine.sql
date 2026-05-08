CREATE TABLE IF NOT EXISTS mechanic_quarantine (
    id TEXT PRIMARY KEY,
    removed_at TEXT NOT NULL DEFAULT (datetime('now')),
    expires_at TEXT NOT NULL,
    source_table TEXT NOT NULL,
    source_id TEXT,
    reason TEXT NOT NULL,
    diagnosis TEXT NOT NULL,
    repair_run_id TEXT,
    row_payload_json TEXT NOT NULL,
    row_hash TEXT NOT NULL,
    restored_at TEXT,
    restore_result TEXT
);

CREATE INDEX IF NOT EXISTS idx_mechanic_quarantine_source
    ON mechanic_quarantine(source_table, source_id);

CREATE INDEX IF NOT EXISTS idx_mechanic_quarantine_expires
    ON mechanic_quarantine(expires_at);
