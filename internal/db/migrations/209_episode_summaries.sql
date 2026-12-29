-- Episode summaries about content (dreaming plan F2, issue #32,
-- docs/design/dreaming-f2-episodes.md).
--
-- WHY. The post-turn episode summary recorded how a turn ran (goal = first sentence of the
-- message, tool names, outcome, model, duration), and recall served it as memory. It held no
-- answer, commitment or open question, and its mechanical text was noise in the recall band
-- (F12). Recall needs content; distillation and tool efficacy need the mechanics.
--
-- 1. episode_mechanics holds the mechanics, for diagnostics, distillation and tool efficacy.
--    Recall does not read it: it is not in episodic_memory, memory_fts or embeddings.
--    untrusted_source is the taint mark of the turn (KOP-311), NULL for a clean turn.
CREATE TABLE IF NOT EXISTS episode_mechanics (
    id TEXT PRIMARY KEY,
    content TEXT NOT NULL,
    content_json TEXT,
    importance INTEGER NOT NULL DEFAULT 5,
    memory_state TEXT NOT NULL DEFAULT 'active',
    state_reason TEXT,
    untrusted_source TEXT,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_episode_mechanics_state_created ON episode_mechanics(memory_state, created_at DESC);

-- The existing mechanical rows move out of episodic_memory. The delete triggers of episodic_memory
-- remove their memory_fts, memory_scope and taint rows; their embeddings go first.
INSERT OR IGNORE INTO episode_mechanics (id, content, content_json, importance, memory_state, state_reason, untrusted_source, created_at)
SELECT em.id, em.content, em.content_json, em.importance, em.memory_state, em.state_reason, u.source, em.created_at
  FROM episodic_memory em
  LEFT JOIN episodic_untrusted_source u ON u.episodic_id = em.id
 WHERE em.classification = 'episode_summary';
DELETE FROM embeddings
 WHERE source_table = 'episodic_memory'
   AND source_id IN (SELECT id FROM episodic_memory WHERE classification = 'episode_summary');
DELETE FROM episodic_memory WHERE classification = 'episode_summary';

-- 2. message_untrusted_source marks an assistant reply whose turn read outside-author text. The
--    turn's tool results are not stored as session messages, so curation, which reads the reply
--    later, learns the mark here. Written with the reply, in the same transaction.
CREATE TABLE IF NOT EXISTS message_untrusted_source (
    message_id TEXT PRIMARY KEY,
    source TEXT NOT NULL
);

-- 3. episode_summary_log has one row for each principal message whose turn curation tried to
--    summarize: the record to find the cause of a wrong or missing summary (the exact request and
--    reply bytes) and the watermark (status 'ok', 'skipped', or attempts at the limit: not sent
--    again). episodic_id is the summary row it wrote.
--      status: ok | skipped | error | unparsed | cancelled ('cancelled': a turn started, not an attempt)
CREATE TABLE IF NOT EXISTS episode_summary_log (
    message_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    status TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    episodic_id TEXT,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_episode_summary_log_session ON episode_summary_log(session_id);
