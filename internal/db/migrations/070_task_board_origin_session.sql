-- 070: Agent task-tracking board — work-output capture provenance.
-- origin_session_id ties a work_output task back to the conversation/session that
-- produced it (traceability + dedup of continuation updates so one open
-- work_output task exists per session-thread). Durable tasks
-- (cron/bounty/revenue/agency) leave it NULL.
ALTER TABLE tasks ADD COLUMN origin_session_id TEXT;

-- Board snapshot groups by lane (derived from source) x status and filters
-- terminal items by updated_at age; index the (source,status,updated_at) access
-- path and the origin_session_id dedup lookup.
CREATE INDEX IF NOT EXISTS idx_tasks_source_status_updated ON tasks(source, status, updated_at);
CREATE INDEX IF NOT EXISTS idx_tasks_origin_session ON tasks(origin_session_id);
