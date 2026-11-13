-- A cron job may name a feature (an app-declared group of required settings, KOP-288). While any
-- required setting of that feature is unset, the worker does not run the job.
--
-- NULL or empty means the job has no gate. Every job that existed before this column keeps running
-- exactly as before.
ALTER TABLE cron_jobs ADD COLUMN requires_feature TEXT;
