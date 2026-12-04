-- Memory candidates held for operator review (KOP-311 item 2).
--
-- WHY. Semantic and procedural memory are recalled into every later session. A candidate made
-- from text an outside author wrote (mail, calendar, web, Slack, MCP) would carry an injected
-- instruction into those sessions, where it no longer looks like mail. So such a candidate is
-- held here, not written. It is not recalled. The operator approves it into memory or rejects
-- it with `kopos memory review`.
--
-- episodic_untrusted_source marks an episodic row made from outside-author text, so the
-- consolidation that promotes episodic rows to semantic memory can hold the group. It is a side
-- table, like memory_scope, and the trigger deletes its row with the episodic row.
--
-- This mirrors schemaDDLMemoryReview in internal/db/schema_ddl_memory_review.go. A fresh
-- database gets the tables from the baseline DDL; this file carries them to existing installs.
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
