-- session times become INTEGER epoch milliseconds (KOP-434 phase 2).
--
-- Four columns change: sessions.created_at and updated_at,
-- session_messages.created_at, and turns.created_at.
--
-- sessions and turns are foreign-key parents, and the runner applies this file
-- in one transaction with foreign_keys=ON. A parent cannot be rebuilt here:
-- DROP TABLE runs an implicit DELETE, and ON DELETE CASCADE children lose their
-- rows. So each parent column is copied into a new INTEGER column, dropped, and
-- the new column takes its name. ADD COLUMN cannot take an expression default
-- or NOT NULL without a constant default. An AFTER INSERT trigger on each
-- parent fills a time the insert did not write, so an insert that omits the
-- column still gets the current epoch ms, as the old default gave.
-- session_messages has no children, so it is rebuilt and keeps a true
-- NOT NULL default. The copy keeps rowid order, so messages with the same
-- second keep their order.
--
-- strftime('%s') reads both stored text formats: the Go code wrote RFC3339, and
-- datetime('now') wrote "YYYY-MM-DD HH:MM:SS". A value it cannot read becomes
-- the migration time. Each column fails toward the safe side:
--   sessions.created_at  the session reads as new, so age rules do not expire
--                        or archive it early.
--   sessions.updated_at  the session reads as active now, so the idle sweep
--                        does not expire it early.
--   session_messages.created_at and turns.created_at
--                        the row stays inside the retention window.
--
-- The baseline DDL in internal/db/schema_ddl.go keeps TEXT. A fresh install
-- starts below this version and runs this file too.
DROP TRIGGER IF EXISTS sessions_time_default;
DROP TRIGGER IF EXISTS turns_time_default;
DROP INDEX IF EXISTS idx_sessions_status_updated;
DROP INDEX IF EXISTS idx_turns_session;
DROP INDEX IF EXISTS idx_turns_session_created;

ALTER TABLE sessions ADD COLUMN created_at_ms INTEGER;
ALTER TABLE sessions ADD COLUMN updated_at_ms INTEGER;
UPDATE sessions SET
    created_at_ms = CASE WHEN typeof(created_at) = 'integer' THEN created_at ELSE COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END,
    updated_at_ms = CASE WHEN typeof(updated_at) = 'integer' THEN updated_at ELSE COALESCE(CAST(strftime('%s', updated_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END;
ALTER TABLE sessions DROP COLUMN created_at;
ALTER TABLE sessions DROP COLUMN updated_at;
ALTER TABLE sessions RENAME COLUMN created_at_ms TO created_at;
ALTER TABLE sessions RENAME COLUMN updated_at_ms TO updated_at;
CREATE INDEX idx_sessions_status_updated ON sessions(status, updated_at);
CREATE TRIGGER sessions_time_default AFTER INSERT ON sessions
WHEN NEW.created_at IS NULL OR NEW.updated_at IS NULL
BEGIN
    UPDATE sessions SET
        created_at = COALESCE(created_at, CAST(unixepoch('subsec') * 1000 AS INTEGER)),
        updated_at = COALESCE(updated_at, CAST(unixepoch('subsec') * 1000 AS INTEGER))
    WHERE id = NEW.id;
END;

ALTER TABLE turns ADD COLUMN created_at_ms INTEGER;
UPDATE turns SET
    created_at_ms = CASE WHEN typeof(created_at) = 'integer' THEN created_at ELSE COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END;
ALTER TABLE turns DROP COLUMN created_at;
ALTER TABLE turns RENAME COLUMN created_at_ms TO created_at;
CREATE INDEX idx_turns_session ON turns(session_id, created_at);
CREATE TRIGGER turns_time_default AFTER INSERT ON turns
WHEN NEW.created_at IS NULL
BEGIN
    UPDATE turns SET created_at = CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE id = NEW.id;
END;

CREATE TABLE session_messages_new (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id),
    parent_id TEXT,
    role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system', 'tool')),
    content TEXT NOT NULL,
    usage_json TEXT,
    topic_tag TEXT,
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    content_parts_json TEXT
);
INSERT INTO session_messages_new (id, session_id, parent_id, role, content, usage_json, topic_tag, created_at, content_parts_json)
SELECT id, session_id, parent_id, role, content, usage_json, topic_tag,
       CASE WHEN typeof(created_at) = 'integer' THEN created_at ELSE COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END,
       content_parts_json
FROM session_messages ORDER BY rowid;
DROP TABLE session_messages;
ALTER TABLE session_messages_new RENAME TO session_messages;
CREATE INDEX idx_session_messages_session ON session_messages(session_id, created_at);
