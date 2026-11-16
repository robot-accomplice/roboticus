-- KOP-297: scheduler run policy.
--
-- late_window_ms: how late a scheduled run may start. A later run is skipped and recorded as
--   skipped_missed. NULL or 0 means no limit.
-- active_hours: a daily window "[TZ=Zone ]HH:MM-HH:MM". Outside it a scheduled run is deferred to
--   the next opening and recorded as deferred_inactive. NULL or empty means always active.
-- silent: 1 means the run sends a message only when it has something to report. A run with nothing
--   to report is recorded as quiet.
-- cron_runs.reason: which policy acted on the run, and why.
--
-- Every job that existed before these columns keeps running exactly as before.
ALTER TABLE cron_jobs ADD COLUMN late_window_ms INTEGER;
ALTER TABLE cron_jobs ADD COLUMN active_hours TEXT;
ALTER TABLE cron_jobs ADD COLUMN silent INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cron_runs ADD COLUMN reason TEXT;
