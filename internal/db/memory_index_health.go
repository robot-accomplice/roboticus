// Code organization: index-health coverage probe, split from hygiene (~500-line cap).
package db

import "context"

// MemoryIndexHealth reports derived-index coverage of ACTIVE long-term memory: how
// many active semantic/episodic memories exist versus how many are missing their
// derived FTS row or their embedding row. A non-zero missing count is the RCA CC-3
// defect — active memory that is DARK to recall because a pruned->active transition
// fires no FTS/embedding trigger (see repairReactivatedMemoryDerivedRows). Two
// consumers read it: the retrieval assembler (to render a degraded gap instead of a
// false "no memory" denial) and observability (the #5 coverage metric).
type MemoryIndexHealth struct {
	ActiveSemantic           int64
	SemanticMissingFTS       int64
	SemanticMissingEmbedding int64
	ActiveEpisodic           int64
	EpisodicMissingFTS       int64
	EpisodicMissingEmbedding int64
}

// ActiveTotal is the count of active semantic + episodic memories.
func (h MemoryIndexHealth) ActiveTotal() int64 { return h.ActiveSemantic + h.ActiveEpisodic }

// MissingFTSTotal is the count of active memories with no derived FTS row — the
// primary recall-darkness signal (FTS backs the keyword/hybrid legs of retrieval).
func (h MemoryIndexHealth) MissingFTSTotal() int64 {
	return h.SemanticMissingFTS + h.EpisodicMissingFTS
}

// FTSDegraded reports whether any active memory is missing its FTS row, i.e. an
// empty retrieval result cannot be trusted to mean "no memory exists".
func (h MemoryIndexHealth) FTSDegraded() bool { return h.MissingFTSTotal() > 0 }

// MemoryIndexHealth counts active memory against its derived FTS + embedding rows.
// The missing-count subqueries mirror the NOT EXISTS shape of
// repairReactivatedMemoryDerivedRows / the hygiene embedding reaper EXACTLY so the
// coverage number and the repair target never diverge. Episodic active states match
// the reactivation pass ('active','promoted'); embeddings key on (source_table,
// source_id) per migration 039. One round-trip; read-only.
func (s *Store) MemoryIndexHealth(ctx context.Context) (MemoryIndexHealth, error) {
	var h MemoryIndexHealth
	err := s.QueryRowContext(ctx, `
		SELECT
		  (SELECT COUNT(*) FROM semantic_memory sm WHERE sm.memory_state = 'active'),
		  (SELECT COUNT(*) FROM semantic_memory sm WHERE sm.memory_state = 'active'
		     AND NOT EXISTS (SELECT 1 FROM memory_fts f
		        WHERE f.source_table = 'semantic_memory' AND f.source_id = sm.id)),
		  (SELECT COUNT(*) FROM semantic_memory sm WHERE sm.memory_state = 'active'
		     AND NOT EXISTS (SELECT 1 FROM embeddings e
		        WHERE e.source_table = 'semantic_memory' AND e.source_id = sm.id)),
		  (SELECT COUNT(*) FROM episodic_memory em WHERE em.memory_state IN ('active','promoted')),
		  (SELECT COUNT(*) FROM episodic_memory em WHERE em.memory_state IN ('active','promoted')
		     AND NOT EXISTS (SELECT 1 FROM memory_fts f
		        WHERE f.source_table = 'episodic_memory' AND f.source_id = em.id)),
		  (SELECT COUNT(*) FROM episodic_memory em WHERE em.memory_state IN ('active','promoted')
		     AND NOT EXISTS (SELECT 1 FROM embeddings e
		        WHERE e.source_table = 'episodic_memory' AND e.source_id = em.id))
	`).Scan(
		&h.ActiveSemantic, &h.SemanticMissingFTS, &h.SemanticMissingEmbedding,
		&h.ActiveEpisodic, &h.EpisodicMissingFTS, &h.EpisodicMissingEmbedding,
	)
	if err != nil {
		return MemoryIndexHealth{}, err
	}
	return h, nil
}
