// Code organization: reactivation-rebuild pass split from hygiene.go (~500-line cap).
package db

import "context"

// repairReactivatedMemoryDerivedRows rebuilds the FTS rows for memories that are ACTIVE but
// missing from memory_fts — the exact inverse of repairInactiveMemoryDerivedRows (hygiene.go).
//
// Decay-hygiene DELETEs a memory's derived rows when it goes inactive, but the reactivation
// paths (migration 083, StoreSemantic upsert, reinforce-on-recall) heal only the base
// memory_state. The FTS triggers key on INSERT / UPDATE OF value|content — never on
// memory_state — so a pruned->active transition fires no trigger and the memory stays dark to
// recall (RCA CC-3: 75% of active semantic memory on prod was unrecallable, rendering false
// "no memory" denials). This pass, run each maintenance cycle right after the delete pass,
// closes that gap systemically.
//
// Set-based and idempotent (NOT EXISTS guard), and it mirrors each trigger's content/category
// columns EXACTLY (semantic -> value/category, episodic -> content/classification; migrations
// 037/038/048) so trigger-built and rebuild-built FTS rows are byte-identical — any divergence
// would reintroduce drift.
//
// Embeddings are deliberately NOT rebuilt here: that is owned by the async
// phaseEmbeddingBackfill outbox, which already targets active-but-missing-embedding rows.
// Embedding is a network/GPU call and must not run inside the hygiene writer transaction.
func (s *Store) repairReactivatedMemoryDerivedRows(ctx context.Context) (ftsRows int64, err error) {
	semResult, err := s.ExecContext(ctx,
		`INSERT INTO memory_fts (content, source_table, source_id, category)
		 SELECT sm.value, 'semantic_memory', sm.id, sm.category
		   FROM semantic_memory sm
		  WHERE sm.memory_state = 'active'
		    AND NOT EXISTS (
		      SELECT 1 FROM memory_fts f
		       WHERE f.source_table = 'semantic_memory' AND f.source_id = sm.id
		    )`)
	if err != nil {
		return 0, err
	}
	if n, countErr := semResult.RowsAffected(); countErr == nil {
		ftsRows += n
	}

	epiResult, err := s.ExecContext(ctx,
		`INSERT INTO memory_fts (content, source_table, source_id, category)
		 SELECT em.content, 'episodic_memory', em.id, em.classification
		   FROM episodic_memory em
		  WHERE em.memory_state IN ('active', 'promoted')
		    AND NOT EXISTS (
		      SELECT 1 FROM memory_fts f
		       WHERE f.source_table = 'episodic_memory' AND f.source_id = em.id
		    )`)
	if err != nil {
		return ftsRows, err
	}
	if n, countErr := epiResult.RowsAffected(); countErr == nil {
		ftsRows += n
	}
	return ftsRows, nil
}
