-- Add created_at index on turn_diagnostic_events so age-bounded hygiene deletes
-- and recent-diagnostics queries use an index instead of a full table scan.
CREATE INDEX IF NOT EXISTS idx_turn_diagnostic_events_created_at ON turn_diagnostic_events(created_at);
