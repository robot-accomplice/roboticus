-- delivery_queue's idempotency key is enforced by the DATABASE, not by a mutex (KOP-110 (#344) follow-up).
--
-- KOP-110 (#344) gave outbound mail a PRIMARY KEY on its idempotency key, so the INSERT either wins the claim
-- or conflicts, in one statement, with no read-then-write race. The delivery queue got the same
-- FEATURE and not the same MECHANISM: a plain index, and a SELECT-then-INSERT guarded by an
-- in-process mutex.
--
-- A mutex serializes goroutines in one process. It does nothing across two processes on the same
-- state.db -- a deploy overlap, an operator running a CLI beside the daemon, a stray second daemon
-- -- and nothing at all for a future caller that reaches the queue without going through that one
-- locked method. In every one of those the read-then-write window is open and the duplicate is
-- delivered, which is the exact failure the key exists to prevent.
--
-- PARTIAL, because idempotency_key is NOT NULL DEFAULT '' and most rows have no key: a plain UNIQUE
-- would make the second keyless message a constraint violation. Only real keys are constrained.

-- Pre-existing duplicates must go first or the index cannot be built. Keep the EARLIEST row per key:
-- it is the one whose id was returned to the caller and may already have been delivered, so the
-- later rows are the duplicates by definition.
DELETE FROM delivery_queue
WHERE idempotency_key != ''
  AND id NOT IN (
    SELECT id FROM delivery_queue d2
    WHERE d2.idempotency_key = delivery_queue.idempotency_key
    ORDER BY d2.created_at ASC, d2.id ASC
    LIMIT 1
  );

DROP INDEX IF EXISTS idx_delivery_queue_idem;

CREATE UNIQUE INDEX IF NOT EXISTS idx_delivery_queue_idem
    ON delivery_queue(idempotency_key)
    WHERE idempotency_key != '';
