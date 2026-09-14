-- Yield-resume dead-letter visibility (v1.6.0 ABORT remediation, C2 / AD-15). resume_error records
-- why a claimed resume did NOT complete — e.g. the daemon was shut down mid-resume, so RunPipeline
-- returned a context-cancellation after resumed_at was already stamped. Under the at-most-once rule
-- the claim is never auto-released (the approved, possibly side-effecting tool may already have run
-- and the reloaded session projection drops tool messages, so an automatic re-sweep could
-- double-execute). Without this column such a turn was permanently and SILENTLY stranded:
-- resumed_at non-NULL means ListApprovedUnresumed never surfaces it again, and nothing recorded the
-- gap. A non-NULL resume_error makes the stranded row queryable (a dead-letter queue) so an operator
-- can see it and deliberately re-open it for resume (ReopenForResume), judging tool-rerun safety.
ALTER TABLE approval_requests ADD COLUMN resume_error TEXT;
