-- Allow explicit operator forget_memory supersession of durable semantic facts while
-- still blocking automated retirement (decay prune, dedup, contradiction sweep).
DROP TRIGGER IF EXISTS semantic_durable_retire_guard;

CREATE TRIGGER semantic_durable_retire_guard
BEFORE UPDATE OF memory_state ON semantic_memory
WHEN OLD.durability = 'durable' AND OLD.memory_state = 'active' AND NEW.memory_state <> 'active'
     AND NOT (NEW.memory_state = 'stale' AND NEW.superseded_by IS NOT NULL
              AND NEW.state_reason = 'superseded by a newer durable fact')
     AND NOT (NEW.memory_state = 'superseded'
              AND NEW.state_reason LIKE 'operator forget:%')
BEGIN
    SELECT RAISE(ABORT, 'durable fact: only a newer durable fact or operator forget_memory can supersede it');
END;
