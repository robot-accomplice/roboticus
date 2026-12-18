-- KOP-170: bind parked browser actuation approvals to the sanitized page
-- (scheme://host/path, never query strings or raw page text) observed when the
-- request was parked, so resumed approvals fail closed if the page changed.
ALTER TABLE approval_requests ADD COLUMN page_binding TEXT NOT NULL DEFAULT '';
