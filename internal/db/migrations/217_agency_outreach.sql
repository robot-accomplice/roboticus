-- Dreaming Phase 3 item 3: the agent messages the operator unasked with a proposal it generated.
--
-- WHY. Each attempt is recorded with its outcome and reason (sent, failed, held), so the daily
-- cap and the interval count real sends, an idea is never sent twice, and a missing message can
-- be traced (Rule 13).
CREATE TABLE IF NOT EXISTS agency_outreach (
    id TEXT PRIMARY KEY,
    idea_id TEXT NOT NULL,
    status TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    platforms TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX IF NOT EXISTS idx_agency_outreach_idea ON agency_outreach(idea_id, status);
CREATE INDEX IF NOT EXISTS idx_agency_outreach_created ON agency_outreach(status, created_at);
