-- Durable facts (issue #32, docs/design/dreaming-durable-facts.md).
--
-- WHY. Every active semantic row decays while nothing reinforces it, and the decay floor sits below
-- the prune threshold, so every unreinforced fact is pruned in the end: the principal's home, family
-- and standing preferences included. A durable fact stays until a newer durable fact supersedes it.
--
-- 1. semantic_memory.durability: NULL (not decided yet), 'durable' or 'decaying'. The idle curation
--    step fact_durability decides it for fact rows.
ALTER TABLE semantic_memory ADD COLUMN durability TEXT CHECK (durability IN ('durable', 'decaying'));
CREATE INDEX IF NOT EXISTS idx_semantic_durability ON semantic_memory(category, durability, memory_state);

-- 2. One place enforces the rule. An active durable row leaves the active set only by supersession
--    from the durability step (stale, with superseded_by and this exact reason). Every other retirement
--    path (decay prune, dedup, the embedding-based contradiction phase, any path added later) fails
--    loudly here instead of retiring a durable fact without a trace. DELETE is not covered: deleting a
--    session, with its facts, is the principal's own act.
CREATE TRIGGER IF NOT EXISTS semantic_durable_retire_guard
BEFORE UPDATE OF memory_state ON semantic_memory
WHEN OLD.durability = 'durable' AND OLD.memory_state = 'active' AND NEW.memory_state <> 'active'
     AND NOT (NEW.memory_state = 'stale' AND NEW.superseded_by IS NOT NULL
              AND NEW.state_reason = 'superseded by a newer durable fact')
BEGIN
    SELECT RAISE(ABORT, 'durable fact: only a newer durable fact can supersede it');
END;

-- 2b. The authority the pipeline resolved for each stored user message. Only a fact that the principal
--     stated (operator authority) can be durable.
CREATE TABLE IF NOT EXISTS message_authority (
    message_id TEXT PRIMARY KEY,
    authority TEXT NOT NULL,
    recorded_at TEXT NOT NULL DEFAULT (datetime('now'))
);
-- The user messages stored before this migration are marked unrecorded: curation decides their
-- facts by the session scope (the pipeline's own authority rules for that chat). A message stored
-- later with no row (a failed write) is not the principal's.
INSERT OR IGNORE INTO message_authority (message_id, authority)
SELECT id, 'unrecorded' FROM session_messages WHERE role = 'user';

-- 3. The record of each decision (one row per fact) and of each supersession call, with the exact
--    request and response, for root-cause work.
CREATE TABLE IF NOT EXISTS fact_durability_log (
    semantic_id TEXT PRIMARY KEY,
    status TEXT NOT NULL,
    durability TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    reason TEXT,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS fact_supersession_log (
    id TEXT PRIMARY KEY,
    semantic_id TEXT NOT NULL,
    status TEXT NOT NULL,
    candidates TEXT,
    superseded TEXT,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_fact_supersession_semantic ON fact_supersession_log(semantic_id);
