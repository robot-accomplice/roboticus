package db

import "context"

func (s *Store) repairOrphanReactTraces(ctx context.Context) (int64, error) {
	result, err := s.ExecContext(ctx,
		`DELETE FROM react_traces
		  WHERE pipeline_trace_id NOT IN (SELECT id FROM pipeline_traces)`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) repairInactiveMemoryDerivedRows(ctx context.Context) (indexRows int64, ftsRows int64, embeddingRows int64, err error) {
	indexResult, err := s.ExecContext(ctx,
		`DELETE FROM memory_index
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_index.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_index.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return 0, 0, 0, err
	}
	if n, countErr := indexResult.RowsAffected(); countErr == nil {
		indexRows = n
	}

	ftsResult, err := s.ExecContext(ctx,
		`DELETE FROM memory_fts
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_fts.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_fts.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return indexRows, 0, 0, err
	}
	if n, countErr := ftsResult.RowsAffected(); countErr == nil {
		ftsRows = n
	}

	// Third derived structure: the vector index. Embeddings whose source memory is
	// no longer active still surface the stale content via semantic/vector retrieval,
	// bypassing the memory_state filter entirely (the cron-phantom resurfaced through
	// embeddings even after memory_index + memory_fts were cleaned). Scoped to memory
	// source tables only — session_messages / knowledge_facts embeddings are not
	// memory_state-tracked and must not be reaped here.
	embeddingResult, err := s.ExecContext(ctx,
		`DELETE FROM embeddings
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = embeddings.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = embeddings.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return indexRows, ftsRows, 0, err
	}
	if n, countErr := embeddingResult.RowsAffected(); countErr == nil {
		embeddingRows = n
	}

	return indexRows, ftsRows, embeddingRows, nil
}
