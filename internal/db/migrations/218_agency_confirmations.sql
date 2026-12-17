-- Dreaming Phase 3 item 6: the principal confirms or declines a decision that asked for
-- confirmation, and the agent may ask to act alone in a class the principal often confirms.
--
-- WHY. A requires_confirmation decision had no way to be confirmed, so it never ran and no
-- acceptance rate existed. The confirmation is a column, not the outcome, because the outcome
-- goes on to record the execution (executed, execution_failed).
ALTER TABLE agency_decisions ADD COLUMN confirmation TEXT NOT NULL DEFAULT '';
ALTER TABLE agency_decisions ADD COLUMN confirmation_reason TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_agency_decisions_confirmation ON agency_decisions(action_class, confirmation, created_at);

-- One row per request to act alone in one class, with the answers it was based on.
CREATE TABLE IF NOT EXISTS agency_grant_requests (
    id TEXT PRIMARY KEY,
    action_class TEXT NOT NULL,
    confirmed INTEGER NOT NULL,
    declined INTEGER NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    reason TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    decided_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_agency_grant_requests_class ON agency_grant_requests(action_class, status, created_at);
