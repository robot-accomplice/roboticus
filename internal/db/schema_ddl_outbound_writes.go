// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLOutboundWrites is the baseline DDL for the outbound write queue and its attempt trail
// (KOP-291). It mirrors migrations/110_outbound_write_queue.sql, which carries the rationale.
const schemaDDLOutboundWrites = `
CREATE TABLE IF NOT EXISTS outbound_write_queue (
    id              TEXT PRIMARY KEY,
    target          TEXT NOT NULL,
    payload         TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'in_flight', 'succeeded', 'dead_letter')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    max_attempts    INTEGER NOT NULL DEFAULT 5,
    next_retry_at   TEXT NOT NULL DEFAULT (datetime('now')),
    last_error      TEXT,
    created_at      TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_outbound_write_queue_status ON outbound_write_queue(status, next_retry_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_outbound_write_queue_idem ON outbound_write_queue(idempotency_key) WHERE idempotency_key != '';
CREATE TABLE IF NOT EXISTS outbound_write_attempts (
    id         TEXT PRIMARY KEY,
    write_id   TEXT NOT NULL,
    attempt_no INTEGER NOT NULL,
    outcome    TEXT NOT NULL CHECK(outcome IN ('succeeded', 'failed')),
    error      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE (write_id, attempt_no)
);
`
