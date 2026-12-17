// Code organization: part of package db, split from schema_ddl.go (~500-line cap).
package db

// schemaDDLAgencyBounds is the baseline DDL for Dreaming Phase 3 user-defined agency bounds.
// Mirrors migrations/215_agency_bounds.sql, 217_agency_outreach.sql and 218_agency_confirmations.sql.
const schemaDDLAgencyBounds = `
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
    basis_json TEXT NOT NULL DEFAULT '{}',
    outcome TEXT NOT NULL DEFAULT 'pending',
    confirmation TEXT NOT NULL DEFAULT '',
    confirmation_reason TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_agency_decisions_created ON agency_decisions(created_at);
CREATE INDEX IF NOT EXISTS idx_agency_decisions_disposition ON agency_decisions(disposition);
CREATE INDEX IF NOT EXISTS idx_agency_decisions_scope ON agency_decisions(scope);
-- #23: the agency-churn hygiene counts agency_decisions per candidate_id (a correlated
-- COUNT over 'memory-diagnose-<id>' filtered by outcome) once per unresolved_question.
-- Without this index that COUNT full-scans agency_decisions (59846 rows) for every one of
-- thousands of questions, holding the single serialized writer ~57s per hygiene cycle
-- while pruning nothing (the 2026-06-26 writer-contention signal). The composite covers
-- the candidate_id equality + the outcome IN (...) filter.
CREATE INDEX IF NOT EXISTS idx_agency_decisions_candidate_outcome ON agency_decisions(candidate_id, outcome);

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
`
