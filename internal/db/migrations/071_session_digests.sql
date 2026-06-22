CREATE TABLE IF NOT EXISTS session_digests (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id),
    digest_messages_json TEXT NOT NULL DEFAULT '[]',
    proof_summary TEXT NOT NULL DEFAULT '',
    all_preserved INTEGER NOT NULL DEFAULT 0,
    source_tokens INTEGER NOT NULL DEFAULT 0,
    digest_tokens INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_session_digests_session ON session_digests(session_id, created_at DESC);
