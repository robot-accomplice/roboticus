-- Task-scoped scratchpads: externalized working memory for multi-stage work (GH KOP-22 (#253)).
--
-- A scratchpad is the third thing in the memory family and it is NOT the other two:
--   recall_memory        = durable semantic FACTS
--   the agent vault      = durable STRUCTURE
--   a scratchpad         = EPHEMERAL task state with a defined death
--
-- It holds the plan, intermediate findings, partial state, and link maps of a multi-stage run so
-- the turn context can carry POINTERS instead of payloads and re-read on demand.
--
-- Two structures, because the lifecycle has two fundamentally different halves:
--
-- 1. LIVE pads are working_memory rows (entry_type 'scratchpad'), so they inherit the existing
--    session/task scoping, retrieval, and context assembly that executive state already uses.
--    `tags` is the marking primitive AND the query filter -- the same mark that classifies a pad is
--    what selects it later.
--
-- 2. ARCHIVED pads MOVE to scratchpad_archive. This is the load-bearing isolation requirement, and
--    it is deliberately structural rather than a `lifecycle = 'active'` predicate added to every
--    live query. An archived pad from a previous run must never be pulled into today's context --
--    that context pollution is the exact failure this feature exists to prevent -- and a predicate
--    spread across a dozen call sites is one forgotten WHERE clause away from doing precisely that.
--    Once the row is not in working_memory, no live reader can return it, including readers written
--    years from now by someone who never read this comment.
--
-- Archived pads are NOT deleted: a scratchpad from a failed multi-stage run is the recorded state
-- needed to root-cause that failure (Rule 14), so destroying it would burn the forensic trail. They
-- are reachable only by an explicit forensic query naming the run or task, and their growth is
-- bounded by newest-N retention under the mechanic's propose/confirm posture, never by unattended
-- deletion of user-visible data.
--
-- SQLite cannot alter a CHECK constraint in place, so the entry_type expansion rebuilds the table
-- (the same approach migration 044 took). Existing rows are preserved verbatim.

CREATE TABLE working_memory_new (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    entry_type TEXT NOT NULL CHECK(entry_type IN (
        'goal', 'note', 'turn_summary', 'decision', 'observation', 'fact',
        'plan', 'assumption', 'unresolved_question', 'verified_conclusion',
        'decision_checkpoint', 'stopping_criteria', 'scratchpad'
    )),
    content TEXT NOT NULL,
    importance INTEGER NOT NULL DEFAULT 5,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    persisted_at TEXT,
    task_id TEXT,
    payload TEXT,
    tags TEXT
);

INSERT INTO working_memory_new (id, session_id, entry_type, content, importance, created_at, persisted_at, task_id, payload)
SELECT id, session_id, entry_type, content, importance, created_at, persisted_at, task_id, payload
FROM working_memory;

DROP TABLE working_memory;

ALTER TABLE working_memory_new RENAME TO working_memory;

CREATE INDEX IF NOT EXISTS idx_working_memory_session ON working_memory(session_id);
CREATE INDEX IF NOT EXISTS idx_working_memory_task ON working_memory(task_id);
CREATE INDEX IF NOT EXISTS idx_working_memory_entry_type ON working_memory(entry_type);

-- The forensic half. `state` distinguishes a pad still holding its full body from one whose durable
-- wisdom has been distilled out and routed to its proper home, leaving a husk that retention may
-- reclaim. distillation_json records WHERE that wisdom went, so a distillation can be audited
-- rather than taken on trust.
CREATE TABLE IF NOT EXISTS scratchpad_archive (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    task_id TEXT,
    content TEXT NOT NULL,
    tags TEXT,
    payload TEXT,
    state TEXT NOT NULL DEFAULT 'archived' CHECK(state IN ('archived', 'distilled')),
    reason TEXT,
    created_at TEXT NOT NULL,
    archived_at TEXT NOT NULL DEFAULT (datetime('now')),
    distilled_at TEXT,
    distillation_json TEXT
);

CREATE INDEX IF NOT EXISTS idx_scratchpad_archive_session ON scratchpad_archive(session_id);
CREATE INDEX IF NOT EXISTS idx_scratchpad_archive_task ON scratchpad_archive(task_id);
CREATE INDEX IF NOT EXISTS idx_scratchpad_archive_state ON scratchpad_archive(state);
