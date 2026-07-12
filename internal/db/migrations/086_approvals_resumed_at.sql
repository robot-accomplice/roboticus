-- Async approval yield-resume (spine increment 3b). resumed_at stamps when a suspended turn's
-- approved request has been claimed for resume by the reconciler. NULL = approved but not yet
-- resumed (the reconciler's work queue). Claiming is an atomic UPDATE guarded on
-- (status='approved' AND resumed_at IS NULL), so exactly one resume proceeds per request even
-- if the startup sweep and an approval-event trigger race. A separate column (not a new status
-- value) avoids rebuilding the table's status CHECK constraint and keeps the decision (approved)
-- distinct from the resume lifecycle.
ALTER TABLE approval_requests ADD COLUMN resumed_at TEXT;
