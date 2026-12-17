// Code organization: part of package db, split from schema_ddl.go (~500-line cap).
package db

// schemaDDLAgencyBounds is the baseline DDL for Dreaming Phase 3 user-defined agency bounds.
// Mirrors migrations/215_agency_bounds.sql, 217_agency_outreach.sql and 218_agency_confirmations.sql.
const schemaDDLAgencyBounds = `
CREATE TABLE IF NOT EXISTS agency_bounds (
    scenario_id TEXT PRIMARY KEY,
    action_class TEXT NOT NULL,
    posture TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT 'questionnaire',
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX IF NOT EXISTS idx_agency_bounds_action_class ON agency_bounds(action_class);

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
`
