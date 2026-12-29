-- KOP-296: durable turn lifecycle (running/completed/failed/interrupted), crash
-- recovery metadata on turns, active-writer session fence, and operator resolution
-- state on turn_interruptions.
ALTER TABLE turns ADD COLUMN status TEXT NOT NULL DEFAULT 'completed';
ALTER TABLE turns ADD COLUMN ended_at TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN process_id TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN channel TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN reply_recipient TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN input_content TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_turns_status ON turns(status);

ALTER TABLE sessions ADD COLUMN active_writer_run_id TEXT NOT NULL DEFAULT '';

ALTER TABLE turn_interruptions ADD COLUMN resolution TEXT NOT NULL DEFAULT '';
