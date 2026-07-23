-- One row per interrupted turn: what it was doing when something took the turn away from it.
--
-- A cancelled turn previously left no record at all. storeTrace and storeTurnDiagnostics sit on the
-- pipeline's success path, so cancellation skipped both -- losing the forensic record at exactly the
-- moment it is most wanted, and leaving the task open behind it.
--
-- stage is the load-bearing column. It answers "which stage was running when cancellation arrived"
-- from data, which is how the audit of which stages honour ctx gets done without reading every
-- stage and hoping.
--
-- side_effects_committed names what cannot be undone. Cancelling a turn does not un-send an email or
-- un-run a shell command, and a record that omits them describes a turn that did less than it did.
CREATE TABLE IF NOT EXISTS turn_interruptions (
    id TEXT PRIMARY KEY,
    turn_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    stage TEXT NOT NULL DEFAULT '',
    elapsed_ms INTEGER NOT NULL DEFAULT 0,
    tools_completed INTEGER NOT NULL DEFAULT 0,
    tools_in_flight INTEGER NOT NULL DEFAULT 0,
    side_effects_committed TEXT NOT NULL DEFAULT '',
    processes_reaped INTEGER NOT NULL DEFAULT 0,
    reap_ok INTEGER NOT NULL DEFAULT 1,
    quiesced INTEGER NOT NULL DEFAULT 1,
    quiesce_ms INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_turn_interruptions_turn ON turn_interruptions(turn_id);
