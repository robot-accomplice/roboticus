-- Turn time reconciliation (KOP-209).
--
-- total_ms = total_inference_ms + tool_ms + framework_stage_ms + residual_ms.
-- Each bucket comes from the provenance of the event that measured it: timed
-- tool events give tool_ms (wall time, parallel tools counted once), milestone
-- gaps give framework_stage_ms, and residual_ms is time no event measured.
-- residual_ms is signed: a negative value means double recording.
--
-- Before this, readers derived framework latency as total minus model minus
-- tool, so unrecorded time was reported as framework cost. Persisting the
-- residual makes that time visible.
--
-- Additive. Existing rows get 0, which means "not reconciled", not "no time".

ALTER TABLE turn_diagnostics ADD COLUMN tool_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turn_diagnostics ADD COLUMN framework_stage_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turn_diagnostics ADD COLUMN residual_ms INTEGER NOT NULL DEFAULT 0;
