CREATE TABLE IF NOT EXISTS agency_evaluations (
    id TEXT PRIMARY KEY,
    candidate_count INTEGER NOT NULL DEFAULT 0,
    provider_count INTEGER NOT NULL DEFAULT 0,
    execute_allowed INTEGER NOT NULL DEFAULT 0,
    requires_confirmation INTEGER NOT NULL DEFAULT 0,
    propose_only INTEGER NOT NULL DEFAULT 0,
    observe_only INTEGER NOT NULL DEFAULT 0,
    blocked INTEGER NOT NULL DEFAULT 0,
    providers_json TEXT NOT NULL DEFAULT '[]',
    config_json TEXT NOT NULL DEFAULT '{}',
    outcome TEXT NOT NULL DEFAULT 'unknown',
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_agency_evaluations_created ON agency_evaluations(created_at);
CREATE INDEX IF NOT EXISTS idx_agency_evaluations_outcome ON agency_evaluations(outcome);
