-- Dreaming Phase 3 items 4-5: operator-defined agency bounds from the Decision C
-- scenario questionnaire or confirmed conversational rules.
-- Mirrors schemaDDLAgencyBounds in internal/db/schema_ddl_agency_bounds.go.

CREATE TABLE IF NOT EXISTS agency_bounds (
    scenario_id TEXT PRIMARY KEY,
    action_class TEXT NOT NULL,
    posture TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT 'questionnaire',
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX IF NOT EXISTS idx_agency_bounds_action_class ON agency_bounds(action_class);
