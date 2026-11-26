-- approval_requests times become INTEGER epoch milliseconds (KOP-434 phase 2).
--
-- Four columns change: decided_at, timeout_at, created_at and resumed_at.
-- created_at is NOT NULL with a time default. ADD COLUMN cannot take an
-- expression default, so the table is rebuilt. The runner applies this file in
-- one transaction, so the rebuild applies whole or not at all. No foreign key
-- points into approval_requests.
--
-- strftime('%s') reads both stored text formats: timeout_at was written as
-- RFC3339, the others by datetime('now'). A value it cannot read becomes the
-- migration time. Each column fails toward the safe side:
--   created_at  keeps a full retention window instead of a prune on the next sweep.
--   timeout_at  expires on the next sweep, as the Go reader did with an unreadable
--               value. It is never extended.
--   resumed_at  stays non-NULL. A non-NULL resumed_at is the claim that stops a
--               second resume, so a NULL here would run an approved tool again.
--   decided_at  stays non-NULL, so a decided row still reads as decided.
-- NULL stays NULL in the two nullable columns.
--
-- The baseline DDL in internal/db/schema_ddl.go keeps TEXT. A fresh install
-- starts below this version and runs this file too.
CREATE TABLE approval_requests_new (
    id TEXT PRIMARY KEY,
    tool_name TEXT NOT NULL,
    tool_input TEXT NOT NULL,
    session_id TEXT,
    turn_id TEXT,
    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'approved', 'denied', 'timed_out')),
    decided_by TEXT,
    decided_at INTEGER,
    timeout_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    requester_sender_id TEXT,
    requester_platform TEXT,
    resumed_at INTEGER,
    resume_error TEXT,
    matched_rule TEXT
);
INSERT INTO approval_requests_new
    (id, tool_name, tool_input, session_id, turn_id, status, decided_by, decided_at, timeout_at,
     created_at, requester_sender_id, requester_platform, resumed_at, resume_error, matched_rule)
SELECT id, tool_name, tool_input, session_id, turn_id, status, decided_by,
       CASE WHEN decided_at IS NULL THEN NULL
            ELSE COALESCE(CAST(strftime('%s', decided_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END,
       COALESCE(CAST(strftime('%s', timeout_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)),
       COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)),
       requester_sender_id, requester_platform,
       CASE WHEN resumed_at IS NULL THEN NULL
            ELSE COALESCE(CAST(strftime('%s', resumed_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END,
       resume_error, matched_rule
FROM approval_requests;
DROP TABLE approval_requests;
ALTER TABLE approval_requests_new RENAME TO approval_requests;
CREATE INDEX idx_approvals_status ON approval_requests(status);
