-- Fact extraction in idle curation (dreaming plan phase 1, issue #32).
--
-- WHY. Memory did not store the facts the principal states (F1). Curation now sends each
-- principal message to the local maintenance model and stores the typed facts it returns: a
-- searchable sentence in semantic_memory (category 'fact') and the typed triple in
-- knowledge_facts, linked to the sentence and to the message it came from.
--
-- knowledge_facts gains the fields a typed fact needs:
--   * speaker     the session scope of the message (channel:sender), so a fact names who stated it.
--   * valid_until the end of the fact's validity window (YYYY-MM-DD), when it has one.
--   * semantic_id the semantic_memory row that holds the fact's sentence.
ALTER TABLE knowledge_facts ADD COLUMN speaker TEXT;
ALTER TABLE knowledge_facts ADD COLUMN valid_until TEXT;
ALTER TABLE knowledge_facts ADD COLUMN semantic_id TEXT;

-- fact_extraction_log has one row for each principal message that extraction has tried. It is
-- the record to find the cause of a wrong or missing fact (the exact request and reply bytes,
-- the parse result, the time), and the watermark: a message with a row whose status is 'ok' or
-- whose attempts reached the limit is not sent again.
--   status: ok | error | unparsed | cancelled ('cancelled': a turn started, not an attempt)
CREATE TABLE IF NOT EXISTS fact_extraction_log (
    message_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    status TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    strict_parse INTEGER NOT NULL DEFAULT 0,
    facts_written INTEGER NOT NULL DEFAULT 0,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_fact_extraction_log_status ON fact_extraction_log(status, attempts);
