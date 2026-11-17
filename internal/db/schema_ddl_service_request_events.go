// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLServiceRequestEvents is the baseline DDL for service_request_events. It mirrors
// migrations/180_service_request_events.sql, which carries the rationale.
const schemaDDLServiceRequestEvents = `
CREATE TABLE IF NOT EXISTS service_request_events (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id    TEXT NOT NULL,
    from_status   TEXT NOT NULL DEFAULT '',
    to_status     TEXT NOT NULL,
    outcome       TEXT NOT NULL CHECK(outcome IN ('accepted', 'refused')),
    reason        TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(evidence_json)),
    created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_service_request_events_request ON service_request_events(request_id, id);
`
