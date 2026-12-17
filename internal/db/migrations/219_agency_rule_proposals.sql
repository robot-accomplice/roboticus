-- Dreaming Phase 3 item 5: conversational agency-rule proposals.
-- A rule stated by the principal in conversation becomes an agency_bounds entry ONLY after
-- explicit confirmation. Proposals are watermarked per message_id so idle extraction runs once.
CREATE TABLE IF NOT EXISTS agency_rule_proposals (
    id TEXT PRIMARY KEY,
    message_id TEXT NOT NULL UNIQUE,
    session_id TEXT NOT NULL DEFAULT '',
    quote TEXT NOT NULL,
    scenario_id TEXT NOT NULL,
    action_class TEXT NOT NULL,
    posture TEXT NOT NULL,
    rationale TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    reason TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    decided_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_agency_rule_proposals_status ON agency_rule_proposals(status, created_at);

CREATE TABLE IF NOT EXISTS agency_rule_extraction_log (
    message_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    proposals_written INTEGER NOT NULL DEFAULT 0,
    model TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_agency_rule_extraction_log_session ON agency_rule_extraction_log(session_id);
