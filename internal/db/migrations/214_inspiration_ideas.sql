-- Dreaming Phase 3: Inspiration reflection pass and candidate ideas
-- (docs/design/dreaming-plan.md Phase 3 items 1-2).
-- Mirrors schemaDDLInspiration in internal/db/schema_ddl_inspiration.go.

CREATE TABLE IF NOT EXISTS inspiration_ideas (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    rationale TEXT NOT NULL,
    next_step TEXT NOT NULL,
    evidence_json TEXT NOT NULL,
    dedup_hash TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'pending',
    model TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX IF NOT EXISTS idx_inspiration_ideas_status ON inspiration_ideas(status, created_at);

CREATE TABLE IF NOT EXISTS inspiration_log (
    id TEXT PRIMARY KEY,
    status TEXT NOT NULL,
    input_episodes INTEGER NOT NULL DEFAULT 0,
    input_facts INTEGER NOT NULL DEFAULT 0,
    input_loops INTEGER NOT NULL DEFAULT 0,
    ideas_written INTEGER NOT NULL DEFAULT 0,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
