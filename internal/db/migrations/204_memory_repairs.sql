-- memory_repairs records each change the curation repair step makes to stored memory.
--
-- WHY. The repair step changes rows that older code wrote wrongly (RCA 2026-12-09: whole episode
-- summaries copied into semantic memory, promotions grouped on summary boilerplate, relations that
-- span a whole reply). Each change keeps the exact bytes it replaced, so a repair can be checked
-- and undone by hand.
CREATE TABLE IF NOT EXISTS memory_repairs (
    id TEXT PRIMARY KEY,
    rule TEXT NOT NULL,
    source_table TEXT NOT NULL,
    source_id TEXT NOT NULL,
    before_json TEXT NOT NULL,
    action TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_memory_repairs_rule ON memory_repairs(rule, created_at);
