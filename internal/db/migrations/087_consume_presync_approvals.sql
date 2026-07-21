-- Yield-resume introduction guard. Any approval already 'approved' when async resume is first
-- available is from the SYNCHRONOUS model — its turn already ran to completion inline; the row
-- is an audit record, not a suspended turn. Stamp such rows resumed so the async reconciler does
-- not resurrect and RE-EXECUTE them (a double-execution hazard when async is enabled on a DB with
-- prior sync approvals). New async approvals are created with resumed_at NULL and picked up
-- normally when approved.
UPDATE approval_requests SET resumed_at = datetime('now') WHERE status = 'approved' AND resumed_at IS NULL;
