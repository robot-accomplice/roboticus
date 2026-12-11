-- Correction capture, scenario S1 (docs/design/dreaming-corrections.md).
--
-- WHY. When the principal corrects the agent, the correction lived only in the session history, so a
-- later session could make the same mistake again. The idle curation step correction_capture reads
-- each principal message after an assistant reply and writes a lesson when the message corrects the
-- assistant.

-- 1. One row per lesson. group_id is the id of the first lesson of the same mistake: a lesson that
--    repeats none has group_id = id. The S1 measure counts the lessons of each group. group_id is a
--    label, not a reference: deleting the first lesson (with its session) leaves the group intact.
CREATE TABLE IF NOT EXISTS lesson_memory (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL,
    message_id TEXT NOT NULL UNIQUE,
    session_id TEXT NOT NULL,
    corrected_at TEXT NOT NULL,
    quote TEXT NOT NULL,
    mistake TEXT NOT NULL,
    situation TEXT NOT NULL,
    lesson TEXT NOT NULL,
    class TEXT NOT NULL DEFAULT '',
    memory_state TEXT NOT NULL DEFAULT 'active',
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_lesson_group ON lesson_memory(group_id);
CREATE INDEX IF NOT EXISTS idx_lesson_session ON lesson_memory(session_id);

-- 2. One row per checked principal message, with the exact request and response of each of the
--    three calls (detect, confirm, repeat), for root-cause work (Rule 13).
CREATE TABLE IF NOT EXISTS correction_log (
    message_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    status TEXT NOT NULL,
    act TEXT,
    reason TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    lesson_id TEXT,
    model TEXT,
    request TEXT,
    response TEXT,
    confirm_request TEXT,
    confirm_response TEXT,
    repeat_request TEXT,
    repeat_response TEXT,
    error TEXT,
    duration_ms INTEGER,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_correction_log_session ON correction_log(session_id);
