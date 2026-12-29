// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLMemoryReview is the baseline DDL for memory candidates held for review and the mark on
// episodic rows made from outside-author text (KOP-311). The rationale lives in
// migrations/202_memory_review_queue.sql.
const schemaDDLMemoryReview = `
CREATE TABLE IF NOT EXISTS memory_review_queue (
    id TEXT PRIMARY KEY,
    layer TEXT NOT NULL,
    origin TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT '',
    key TEXT NOT NULL,
    value TEXT NOT NULL,
    provenance TEXT NOT NULL,
    scopes_json TEXT,
    untrusted_source TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    decided_by TEXT,
    decision_reason TEXT,
    decided_at INTEGER,
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX IF NOT EXISTS idx_memory_review_queue_status ON memory_review_queue(status, created_at);
CREATE TABLE IF NOT EXISTS episodic_untrusted_source (
    episodic_id TEXT PRIMARY KEY,
    source TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE TRIGGER IF NOT EXISTS trg_episodic_untrusted_source_cleanup AFTER DELETE ON episodic_memory
BEGIN
    DELETE FROM episodic_untrusted_source WHERE episodic_id = OLD.id;
END;
`
