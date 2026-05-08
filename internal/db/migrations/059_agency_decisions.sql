CREATE TABLE IF NOT EXISTS agency_decisions (
    id TEXT PRIMARY KEY,
    candidate_id TEXT NOT NULL,
    summary TEXT NOT NULL,
    scope TEXT NOT NULL,
    action_class TEXT NOT NULL,
    disposition TEXT NOT NULL CHECK(disposition IN ('observe_only', 'propose_only', 'execute_allowed', 'requires_confirmation', 'blocked')),
    reason TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '[]',
    config_json TEXT NOT NULL DEFAULT '{}',
    outcome TEXT NOT NULL DEFAULT 'pending',
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_agency_decisions_created ON agency_decisions(created_at);
CREATE INDEX IF NOT EXISTS idx_agency_decisions_disposition ON agency_decisions(disposition);
CREATE INDEX IF NOT EXISTS idx_agency_decisions_scope ON agency_decisions(scope);
