-- KOP-320: split inference cost accounting by source (interactive, cron, subagent)
-- and nullable job_id, and allow per-cron-job model pinning and fallback control.
ALTER TABLE inference_costs ADD COLUMN source TEXT NOT NULL DEFAULT 'interactive';
ALTER TABLE inference_costs ADD COLUMN job_id TEXT;
CREATE INDEX IF NOT EXISTS idx_inference_costs_source_day ON inference_costs(source, created_at);

ALTER TABLE cron_jobs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE cron_jobs ADD COLUMN allow_fallback INTEGER NOT NULL DEFAULT 1;
