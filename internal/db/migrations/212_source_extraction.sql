-- Source extraction, dreaming plan F6 (docs/design/dreaming-f6-sources.md).
--
-- WHY. Fact extraction read only the principal's messages, so the facts in mail, web pages and
-- other tool results never reached memory. The idle curation step source_extraction sends each
-- chunk of an outside-author tool result to the maintenance model and stores the facts it returns,
-- each with its source.

-- 1. One row per chunk of a tool result, with the exact request and response (Rule 13). A chunk
--    whose text was already extracted is recorded as 'duplicate' with the chunk it repeats.
CREATE TABLE IF NOT EXISTS source_extraction_log (
    tool_call_id TEXT NOT NULL,
    chunk INTEGER NOT NULL,
    session_id TEXT NOT NULL,
    tool_name TEXT NOT NULL,
    chunk_sha TEXT NOT NULL,
    chunks INTEGER NOT NULL,
    status TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    strict_parse INTEGER NOT NULL DEFAULT 0,
    facts_written INTEGER NOT NULL DEFAULT 0,
    duplicate_of TEXT,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER,
    updated_at TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (tool_call_id, chunk)
);
CREATE INDEX IF NOT EXISTS idx_source_extraction_sha ON source_extraction_log(chunk_sha, status);
CREATE INDEX IF NOT EXISTS idx_source_extraction_session ON source_extraction_log(session_id);

-- 2. The review queue tells the operator once about each held candidate. NULL = not announced yet.
ALTER TABLE memory_review_queue ADD COLUMN notified_at INTEGER;
