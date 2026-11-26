-- consent_requests.created_at becomes INTEGER epoch milliseconds (KOP-434 phase 2).
--
-- Migration 194 converted expires_at and resolved_at. created_at waited for the
-- retention prune to compare each row with a cutoff of its own storage type.
-- SQLite orders every INTEGER before every TEXT, so the old text cutoff would
-- have pruned every converted row.
--
-- created_at is NOT NULL with a time default. ADD COLUMN cannot take an
-- expression default, so the table is rebuilt. The runner applies this file in
-- one transaction, so the rebuild applies whole or not at all.
--
-- strftime('%s') reads both stored text formats. A value it cannot read takes
-- the migration time, so the row keeps a full retention window. The index is
-- dropped with the old table and made again.
--
-- The baseline DDL in internal/db/schema_ddl.go keeps TEXT. A fresh install
-- starts below this version and runs this file too.
CREATE TABLE consent_requests_new (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id),
    origin_channel TEXT NOT NULL DEFAULT '',
    origin_recipient TEXT NOT NULL DEFAULT '',
    requesting_channel TEXT NOT NULL DEFAULT '',
    requesting_recipient TEXT NOT NULL DEFAULT '',
    consent_type TEXT NOT NULL DEFAULT 'cross_channel',
    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'fulfilled', 'granted', 'denied')),
    granted_by TEXT,
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    expires_at INTEGER,
    resolved_at INTEGER
);
INSERT INTO consent_requests_new
    (id, session_id, origin_channel, origin_recipient, requesting_channel, requesting_recipient,
     consent_type, status, granted_by, created_at, expires_at, resolved_at)
SELECT id, session_id, origin_channel, origin_recipient, requesting_channel, requesting_recipient,
       consent_type, status, granted_by,
       COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)),
       expires_at, resolved_at
FROM consent_requests;
DROP TABLE consent_requests;
ALTER TABLE consent_requests_new RENAME TO consent_requests;
CREATE INDEX idx_consent_requests_session ON consent_requests(session_id, status);
