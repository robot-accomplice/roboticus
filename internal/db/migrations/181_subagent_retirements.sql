-- Audit trail for subagent retirement (POST /api/subagents/retire-unused).
--
-- Retirement disables a subagent (enabled = 0); it no longer deletes the row. One row here is
-- written in the SAME transaction as each disable, so a subagent never goes dark without evidence
-- of which one, the last use the decision saw, why, and who asked.
--
-- last_used_at is the last REAL activity the retirement query derived (latest session reply or
-- delegation outcome, else created_at). It is NOT sub_agents.last_used_at: the daemon stamps that
-- column for every subagent at startup, so it records "loaded", not "used".
CREATE TABLE IF NOT EXISTS subagent_retirements (
    id           TEXT PRIMARY KEY,
    subagent_id  TEXT NOT NULL,
    name         TEXT NOT NULL,
    last_used_at TEXT NOT NULL,
    reason       TEXT NOT NULL,
    actor        TEXT NOT NULL,
    created_at   TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_subagent_retirements_name ON subagent_retirements(name, created_at);
