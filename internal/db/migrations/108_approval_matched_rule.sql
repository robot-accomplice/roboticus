-- An approval may now be caused by an argument-aware rule under [[approvals.rules]] (KOP-373), not
-- only by the gated_tools name list. matched_rule names the rule that caused THIS row.
--
-- The row is the operator-facing approval queue, so the name belongs here: with several rules in
-- play, an operator who cannot see which one stopped a call cannot tell a rule that works from one
-- that is too wide.
--
-- NULL or empty means the gated_tools name list caused the ask. Every row that existed before this
-- column reads that way, which is what it was.
ALTER TABLE approval_requests ADD COLUMN matched_rule TEXT;
