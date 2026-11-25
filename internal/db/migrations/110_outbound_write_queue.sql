-- Outbound write queue with retry, dead-letter and replay (KOP-291, PM Phase 0 E3).
-- An app tool that writes to an external system (a tracker, for example) used to lose the write when
-- the target was down. This queue keeps the write until the target accepts it or an operator
-- decides what to do with it.
--
-- WHY A TABLE MODELLED ON delivery_queue AND NOT ON actuation_ledger. delivery_queue already
-- solves "hold a write, retry it, give up loudly". actuation_ledger records what an agent did, for
-- a different purpose, and has no retry state.
--
-- WHY A SECOND TABLE FOR ATTEMPTS. delivery_queue keeps one attempts counter and the LAST error. A
-- write that fails three times for three different reasons then shows only the third reason, and
-- the first two are gone when someone asks why it dead-lettered. outbound_write_attempts holds one
-- row per attempt with its outcome and error, so the failure can be traced after the fact.
--
-- WHY attempts KEEPS COUNTING AFTER A REPLAY. attempt_no is unique per write, so the trail reads in
-- order across replays. A replayed write therefore gets one more attempt: if the target is still
-- down it dead-letters again at once, the same way a replayed delivery does.
--
-- WHY THE IDEMPOTENCY INDEX IS UNIQUE AND PARTIAL. The key is enforced by the database, not by an
-- in-process mutex, which does nothing across two processes on one state.db. It is partial because
-- idempotency_key is NOT NULL DEFAULT '' and most rows carry no key: a plain UNIQUE would reject the
-- second keyless write. Same reasoning as migration 096 for delivery_queue.
CREATE TABLE IF NOT EXISTS outbound_write_queue (
    id              TEXT PRIMARY KEY,
    target          TEXT NOT NULL,
    payload         TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'in_flight', 'succeeded', 'dead_letter')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    max_attempts    INTEGER NOT NULL DEFAULT 5,
    next_retry_at   TEXT NOT NULL DEFAULT (datetime('now')),
    last_error      TEXT,
    created_at      TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_outbound_write_queue_status ON outbound_write_queue(status, next_retry_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_outbound_write_queue_idem ON outbound_write_queue(idempotency_key) WHERE idempotency_key != '';

CREATE TABLE IF NOT EXISTS outbound_write_attempts (
    id         TEXT PRIMARY KEY,
    write_id   TEXT NOT NULL,
    attempt_no INTEGER NOT NULL,
    outcome    TEXT NOT NULL CHECK(outcome IN ('succeeded', 'failed')),
    error      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE (write_id, attempt_no)
);
