-- cron times become INTEGER epoch milliseconds (KOP-434 phase 2).
--
-- Four columns change: cron_jobs.last_run_at, next_run_at and lease_expires_at,
-- and cron_runs.timestamp.
--
-- cron_runs.job_id is a foreign key into cron_jobs, and the runner applies this
-- file in one transaction with foreign_keys=ON. So cron_jobs (the parent) is not
-- rebuilt. Each of its columns is copied into a new INTEGER column, dropped, and
-- the new column takes its name. The two indexes on next_run_at are dropped
-- first and made again at the end. cron_runs (the child) is rebuilt, because
-- timestamp is NOT NULL with a time default and ADD COLUMN cannot take an
-- expression default.
--
-- strftime('%s') reads both stored text formats: the Go code wrote RFC3339, and
-- datetime('now') wrote "YYYY-MM-DD HH:MM:SS". A value it cannot read becomes
-- the migration time. Each column fails toward the safe side:
--   lease_expires_at  reads as expired on the next check, so another worker can
--                     take the lease. A lease is a 60 s mutex, not a record.
--   next_run_at       makes the job due now. A job that runs once too soon is
--                     better than a job that never runs again.
--   last_run_at       stays non-NULL, so the job still reads as run.
--   timestamp         keeps the run row inside the retention window.
-- NULL stays NULL in the three nullable cron_jobs columns.
--
-- The baseline DDL in internal/db/schema_ddl.go keeps TEXT. A fresh install
-- starts below this version and runs this file too.
DROP INDEX IF EXISTS idx_cron_jobs_next_run;
DROP INDEX IF EXISTS idx_cron_jobs_enabled;

ALTER TABLE cron_jobs ADD COLUMN last_run_at_ms INTEGER;
ALTER TABLE cron_jobs ADD COLUMN next_run_at_ms INTEGER;
ALTER TABLE cron_jobs ADD COLUMN lease_expires_at_ms INTEGER;
UPDATE cron_jobs SET
    last_run_at_ms = CASE WHEN last_run_at IS NULL THEN NULL
        ELSE COALESCE(CAST(strftime('%s', last_run_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END,
    next_run_at_ms = CASE WHEN next_run_at IS NULL THEN NULL
        ELSE COALESCE(CAST(strftime('%s', next_run_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END,
    lease_expires_at_ms = CASE WHEN lease_expires_at IS NULL THEN NULL
        ELSE COALESCE(CAST(strftime('%s', lease_expires_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)) END;
ALTER TABLE cron_jobs DROP COLUMN last_run_at;
ALTER TABLE cron_jobs DROP COLUMN next_run_at;
ALTER TABLE cron_jobs DROP COLUMN lease_expires_at;
ALTER TABLE cron_jobs RENAME COLUMN last_run_at_ms TO last_run_at;
ALTER TABLE cron_jobs RENAME COLUMN next_run_at_ms TO next_run_at;
ALTER TABLE cron_jobs RENAME COLUMN lease_expires_at_ms TO lease_expires_at;

CREATE INDEX idx_cron_jobs_next_run ON cron_jobs(next_run_at) WHERE enabled = 1;
CREATE INDEX idx_cron_jobs_enabled ON cron_jobs(enabled, next_run_at);

CREATE TABLE cron_runs_new (
    id TEXT PRIMARY KEY DEFAULT (hex(randomblob(16))),
    job_id TEXT NOT NULL REFERENCES cron_jobs(id),
    status TEXT NOT NULL,
    duration_ms INTEGER DEFAULT 0,
    error_msg TEXT DEFAULT '',
    timestamp INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    output_text TEXT,
    reason TEXT
);
INSERT INTO cron_runs_new (id, job_id, status, duration_ms, error_msg, timestamp, output_text, reason)
SELECT id, job_id, status, duration_ms, error_msg,
       COALESCE(CAST(strftime('%s', timestamp) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)),
       output_text, reason
FROM cron_runs;
DROP TABLE cron_runs;
ALTER TABLE cron_runs_new RENAME TO cron_runs;
CREATE INDEX idx_cron_runs_job ON cron_runs(job_id, timestamp);
