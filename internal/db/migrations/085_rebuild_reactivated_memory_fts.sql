-- 085_rebuild_reactivated_memory_fts.sql
--
-- One-time heal for the recall-index coverage gap (foundation RCA CC-3).
--
-- Decay-hygiene DELETEs a memory's memory_fts rows when it goes inactive
-- (repairInactiveMemoryDerivedRows). Reactivation (migration 083, StoreSemantic upsert,
-- reinforce-on-recall) heals ONLY the base memory_state, and no FTS trigger keys on
-- memory_state (they key on INSERT / UPDATE OF value|content — migrations 037/038/048), so
-- every reactivated memory was left DARK to recall. Measured on prod before this heal:
-- 584 / 779 (75%) active semantic memories were missing from memory_fts, producing false
-- "no memory" denials.
--
-- This backfills the FTS row for every ACTIVE memory that lacks one — the STOCK heal for the
-- existing backlog. The repairReactivatedMemoryDerivedRows hygiene pass prevents future drift
-- (the FLOW). Both are needed: a migration alone would re-accumulate drift after the next
-- prune->reactivate cycle.
--
-- Mirrors the FTS trigger content/category columns EXACTLY (semantic -> value/category,
-- episodic -> content/classification) so healed rows are byte-identical to trigger-built ones.
-- Idempotent via the NOT IN guard (a forced re-run adds nothing). Procedural/relationship
-- tiers are not memory_state-tracked and are already covered by migration 048's backfill.
--
-- Embeddings are NOT healed here: SQL cannot compute embeddings. The 54% embedding backlog is
-- owned by the async phaseEmbeddingBackfill outbox, which already targets active-but-missing
-- embedding rows (Rule-16 deferral: embedding heal is an async-outbox responsibility by design).

INSERT INTO memory_fts (content, source_table, source_id, category)
SELECT value, 'semantic_memory', id, category
  FROM semantic_memory
 WHERE memory_state = 'active'
   AND id NOT IN (
     SELECT source_id FROM memory_fts WHERE source_table = 'semantic_memory'
   );

INSERT INTO memory_fts (content, source_table, source_id, category)
SELECT content, 'episodic_memory', id, classification
  FROM episodic_memory
 WHERE memory_state IN ('active', 'promoted')
   AND id NOT IN (
     SELECT source_id FROM memory_fts WHERE source_table = 'episodic_memory'
   );
