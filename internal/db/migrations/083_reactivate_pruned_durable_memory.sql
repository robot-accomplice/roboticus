-- One-time heal: re-activate durable memory that was pruned purely by
-- confidence/importance DECAY while recall ignored the durable tiers (the bug
-- fixed in v1.4.2, PR #181). While recall never reached promoted/durable memory,
-- those entries were never recalled, so they were never reinforced, so their
-- confidence/importance decayed until pruning aged them out — progressive
-- retrograde amnesia that had nothing to do with the memory's real value.
--
-- Now that recall reaches durable memory and reinforces on use, give the decayed
-- casualties a second chance: set them back to 'active' ABOVE the prune floor so a
-- single decay pass won't immediately re-prune them. Reinforce-on-recall then keeps
-- the genuinely-useful ones alive; the truly-unused re-decay and re-prune on the
-- normal consolidation cycle (reversible, self-correcting). Running as a migration
-- makes this a true one-time heal (the migration ledger is the guard), so it never
-- fights the normal, correct pruning that happens post-fix.
--
-- Reverses ONLY the two decay-prune reasons. Entries pruned for a real reason —
-- 'superseded by newer entry' (contradicted), 'within-tier duplicate' (a canonical
-- copy survives), 'derivable tool output' — are correct losses and are left pruned.
-- The reactivation floors sit above the prune thresholds (semantic prune <0.15 ->
-- floor 0.30; episodic prune importance<=1 -> floor 2) so healed memory gets real
-- runway. MAX() never lowers an entry that somehow sits above the floor.

UPDATE semantic_memory
   SET memory_state = 'active',
       state_reason  = NULL,
       confidence    = MAX(confidence, 0.30)
 WHERE memory_state = 'pruned'
   AND state_reason = 'low confidence';

UPDATE episodic_memory
   SET memory_state = 'active',
       state_reason  = NULL,
       importance    = MAX(importance, 2)
 WHERE memory_state = 'pruned'
   AND state_reason = 'low importance and old';
