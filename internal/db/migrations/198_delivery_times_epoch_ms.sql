-- delivery and outbound write queue times become INTEGER epoch milliseconds (KOP-434 phase 2).
--
-- Five columns change: delivery_queue.next_retry_at and created_at,
-- outbound_write_queue.next_retry_at and created_at, and
-- outbound_write_attempts.created_at.
--
-- The three tables have no foreign keys, so each one is rebuilt: create the new
-- table, copy the rows, drop the old table, rename, and make the indexes again.
-- A rebuild is necessary because the columns are NOT NULL with a time default,
-- and ADD COLUMN cannot take an expression default.
--
-- strftime('%s') reads both stored text formats. The delivery Go code wrote
-- RFC3339, the outbound Go code wrote "YYYY-MM-DD HH:MM:SS", and the defaults
-- wrote "YYYY-MM-DD HH:MM:SS". As text, 'T' sorts after ' ', so an RFC3339
-- next_retry_at compared with datetime('now') read as later than now for the
-- rest of its UTC day. After this file both formats are the same instant.
--
-- A value strftime cannot read becomes the migration time. Each column fails
-- toward the safe side:
--   next_retry_at  makes the item due now. A message sent once too soon is
--                  better than a message that never sends.
--   created_at     keeps the row inside the retention window, and the row
--                  still shows in the dead-letter view.
--
-- The baseline DDL in internal/db/schema_ddl.go and
-- internal/db/schema_ddl_outbound_writes.go keeps TEXT. A fresh install starts
-- below this version and runs this file too.

CREATE TABLE delivery_queue_new (
    id TEXT PRIMARY KEY,
    channel TEXT NOT NULL,
    recipient_id TEXT NOT NULL,
    content TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'in_flight', 'delivered', 'dead_letter')),
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    next_retry_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    last_error TEXT,
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
INSERT INTO delivery_queue_new (id, channel, recipient_id, content, idempotency_key, status,
                                attempts, max_attempts, next_retry_at, last_error, created_at)
SELECT id, channel, recipient_id, content, idempotency_key, status, attempts, max_attempts,
       COALESCE(CAST(strftime('%s', next_retry_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)),
       last_error,
       COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER))
FROM delivery_queue;
DROP TABLE delivery_queue;
ALTER TABLE delivery_queue_new RENAME TO delivery_queue;
CREATE INDEX idx_delivery_queue_status ON delivery_queue(status, next_retry_at);
CREATE UNIQUE INDEX idx_delivery_queue_idem ON delivery_queue(idempotency_key) WHERE idempotency_key != '';

CREATE TABLE outbound_write_queue_new (
    id              TEXT PRIMARY KEY,
    target          TEXT NOT NULL,
    payload         TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'in_flight', 'succeeded', 'dead_letter')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    max_attempts    INTEGER NOT NULL DEFAULT 5,
    next_retry_at   INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    last_error      TEXT,
    created_at      INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
INSERT INTO outbound_write_queue_new (id, target, payload, idempotency_key, status, attempts,
                                      max_attempts, next_retry_at, last_error, created_at)
SELECT id, target, payload, idempotency_key, status, attempts, max_attempts,
       COALESCE(CAST(strftime('%s', next_retry_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER)),
       last_error,
       COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER))
FROM outbound_write_queue;
DROP TABLE outbound_write_queue;
ALTER TABLE outbound_write_queue_new RENAME TO outbound_write_queue;
CREATE INDEX idx_outbound_write_queue_status ON outbound_write_queue(status, next_retry_at);
CREATE UNIQUE INDEX idx_outbound_write_queue_idem ON outbound_write_queue(idempotency_key) WHERE idempotency_key != '';

CREATE TABLE outbound_write_attempts_new (
    id         TEXT PRIMARY KEY,
    write_id   TEXT NOT NULL,
    attempt_no INTEGER NOT NULL,
    outcome    TEXT NOT NULL CHECK(outcome IN ('succeeded', 'failed')),
    error      TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    UNIQUE (write_id, attempt_no)
);
INSERT INTO outbound_write_attempts_new (id, write_id, attempt_no, outcome, error, created_at)
SELECT id, write_id, attempt_no, outcome, error,
       COALESCE(CAST(strftime('%s', created_at) AS INTEGER) * 1000, CAST(unixepoch('subsec') * 1000 AS INTEGER))
FROM outbound_write_attempts;
DROP TABLE outbound_write_attempts;
ALTER TABLE outbound_write_attempts_new RENAME TO outbound_write_attempts;
