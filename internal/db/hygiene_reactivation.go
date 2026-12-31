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
	// Read existing FTS keys off the write lock first: memory_fts is an FTS5 virtual
	// table with no B-tree index on (source_table, source_id), so a correlated
	// NOT EXISTS inside ExecContext scans the entire FTS table per row while holding
	// the single serialized writer (observed 1.2s write-lock hold on Mac).
	present := make(map[string]struct{})
	ftsQuery, err := s.QueryContext(ctx,
		`SELECT source_table, source_id FROM memory_fts
		  WHERE source_table IN ('semantic_memory', 'episodic_memory')`)
	if err != nil {
		return 0, err
	}
	for ftsQuery.Next() {
		var tbl, id string
		if scanErr := ftsQuery.Scan(&tbl, &id); scanErr == nil {
			present[tbl+"\x00"+id] = struct{}{}
		}
	}
	if err := ftsQuery.Err(); err != nil {
		_ = ftsQuery.Close()
		return 0, err
	}
	_ = ftsQuery.Close()

	type missingFTSRow struct {
		content     string
		sourceTable string
		sourceID    string
		category    string
	}
	var missing []missingFTSRow

	semQuery, err := s.QueryContext(ctx,
		`SELECT id, value, COALESCE(category, '') FROM semantic_memory WHERE memory_state = 'active'`)
	if err != nil {
		return 0, err
	}
	for semQuery.Next() {
		var id, val, cat string
		if scanErr := semQuery.Scan(&id, &val, &cat); scanErr == nil {
			if _, ok := present["semantic_memory\x00"+id]; !ok {
				missing = append(missing, missingFTSRow{
					content: val, sourceTable: "semantic_memory", sourceID: id, category: cat,
				})
			}
		}
	}
	if err := semQuery.Err(); err != nil {
		_ = semQuery.Close()
		return 0, err
	}
	_ = semQuery.Close()

	epiQuery, err := s.QueryContext(ctx,
		`SELECT id, content, COALESCE(classification, '') FROM episodic_memory WHERE memory_state IN ('active', 'promoted')`)
	if err != nil {
		return 0, err
	}
	for epiQuery.Next() {
		var id, content, cls string
		if scanErr := epiQuery.Scan(&id, &content, &cls); scanErr == nil {
			if _, ok := present["episodic_memory\x00"+id]; !ok {
				missing = append(missing, missingFTSRow{
					content: content, sourceTable: "episodic_memory", sourceID: id, category: cls,
				})
			}
		}
	}
	if err := epiQuery.Err(); err != nil {
		_ = epiQuery.Close()
		return 0, err
	}
	_ = epiQuery.Close()

	if len(missing) == 0 {
		return 0, nil
	}
	for _, row := range missing {
		res, execErr := s.ExecContext(ctx,
			`INSERT INTO memory_fts (content, source_table, source_id, category) VALUES (?, ?, ?, ?)`,
			row.content, row.sourceTable, row.sourceID, row.category)
		if execErr != nil {
			return ftsRows, execErr
		}
		if n, countErr := res.RowsAffected(); countErr == nil {
			ftsRows += n
		}
	}
	return ftsRows, nil
}
