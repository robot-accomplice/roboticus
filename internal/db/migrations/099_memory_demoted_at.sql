-- The demote->delete reversal window was zero days wide, and the deletion is irreversible.
--
-- THE DEFECT. RunHygiene runs repairColdMemory (active -> 'stale' once
-- COALESCE(last_contacted_at, created_at) is older than 90 days) and then repairAgedStaleMemory
-- (hard DELETE of 'stale' rows whose created_at is older than 45 days) in the SAME daily sweep.
-- Because created_at is necessarily at or before last_contacted_at, every row demoted by the first
-- pass already satisfied the second pass's cutoff -- so it was demoted and destroyed within the
-- same sweep. staleMemoryRetentionDays documents a 45-day window in which a demotion can still be
-- reversed; that window never existed. This runs unattended on every install, and unlike the
-- v1.4.2 heal (083_reactivate_pruned_durable_memory.sql, which worked only because pruning then
-- flipped a state flag) a DELETEd row cannot be resurrected by any later migration.
--
-- THE FIX. A reversal window has to be measured from WHEN THE ROW WAS DEMOTED, not from when it
-- was created or last read. demoted_at records that, and repairAgedStaleMemory now cuts on it.
--
-- WHY A TRIGGER RATHER THAN STAMPING AT THE WRITERS. Ten-plus call sites move memory into 'stale'
-- (recurring hygiene, capability-denial and volatile-tool-event hygiene, foreign-identity hygiene,
-- the memory manager, policy ingestion, consolidation). Stamping each one repeats the mistake this
-- codebase already paid for with secret redaction -- added three times, each time missing its
-- siblings -- and would silently mis-date the window the first time a new demotion path is added.
-- The trigger is the sink: a row cannot become 'stale' without being stamped.
--
-- EXISTING STALE ROWS get demoted_at = now rather than their original demotion time, which is
-- unknowable. That grants them a full fresh window instead of deleting them on the first sweep
-- after upgrade -- the conservative direction for data we cannot get back.
--
-- A NULL demoted_at is never deleted (SQL NULL comparison), so any future path that fails to stamp
-- retains the row rather than destroying it. For this defect, lingering is the safe failure.

ALTER TABLE episodic_memory ADD COLUMN demoted_at TEXT;
ALTER TABLE semantic_memory ADD COLUMN demoted_at TEXT;

UPDATE episodic_memory SET demoted_at = datetime('now')
 WHERE memory_state = 'stale' AND demoted_at IS NULL;
UPDATE semantic_memory SET demoted_at = datetime('now')
 WHERE memory_state = 'stale' AND demoted_at IS NULL;

CREATE TRIGGER IF NOT EXISTS episodic_memory_stamp_demoted_at
AFTER UPDATE OF memory_state ON episodic_memory
FOR EACH ROW
WHEN NEW.memory_state = 'stale' AND (OLD.memory_state IS NULL OR OLD.memory_state <> 'stale')
BEGIN
    UPDATE episodic_memory SET demoted_at = datetime('now') WHERE id = NEW.id;
END;

CREATE TRIGGER IF NOT EXISTS semantic_memory_stamp_demoted_at
AFTER UPDATE OF memory_state ON semantic_memory
FOR EACH ROW
WHEN NEW.memory_state = 'stale' AND (OLD.memory_state IS NULL OR OLD.memory_state <> 'stale')
BEGIN
    UPDATE semantic_memory SET demoted_at = datetime('now') WHERE id = NEW.id;
END;

-- A row written directly as 'stale' never passes through the UPDATE trigger, so it would carry a
-- NULL demoted_at and -- since NULL is never matched by the prune -- would be retained forever.
-- Stamping it at insert makes the invariant total: no row can be 'stale' without a demotion
-- timestamp. The NULL guard lets a caller supply an explicit demotion time (a backfill, a test
-- reconstructing a past demotion) without the trigger overwriting it.
CREATE TRIGGER IF NOT EXISTS episodic_memory_stamp_demoted_at_insert
AFTER INSERT ON episodic_memory
FOR EACH ROW
WHEN NEW.memory_state = 'stale' AND NEW.demoted_at IS NULL
BEGIN
    UPDATE episodic_memory SET demoted_at = datetime('now') WHERE id = NEW.id;
END;

CREATE TRIGGER IF NOT EXISTS semantic_memory_stamp_demoted_at_insert
AFTER INSERT ON semantic_memory
FOR EACH ROW
WHEN NEW.memory_state = 'stale' AND NEW.demoted_at IS NULL
BEGIN
    UPDATE semantic_memory SET demoted_at = datetime('now') WHERE id = NEW.id;
END;

-- The prune scans (memory_state, demoted_at); without this it is a full table scan per sweep.
CREATE INDEX IF NOT EXISTS idx_episodic_memory_state_demoted_at
    ON episodic_memory (memory_state, demoted_at);
CREATE INDEX IF NOT EXISTS idx_semantic_memory_state_demoted_at
    ON semantic_memory (memory_state, demoted_at);
