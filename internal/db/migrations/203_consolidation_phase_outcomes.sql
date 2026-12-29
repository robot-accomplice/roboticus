-- consolidation_log records each curation step of a run (the dreaming plan, phase 0).
--
-- WHY. The log kept only how many rows some steps changed. When a run changed nothing, the record
-- could not say whether a step had no input, could not use its input, or skipped it on purpose.
-- phases_json holds one object for each step: name, input, changed, and reason.
--
-- The baseline DDL in internal/db/schema_ddl.go keeps the old columns. A fresh install starts
-- below this version and runs this file too.
ALTER TABLE consolidation_log ADD COLUMN phases_json TEXT NOT NULL DEFAULT '[]';
