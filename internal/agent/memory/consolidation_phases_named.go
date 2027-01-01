// Code organization: part of package memory, split from consolidation_phases.go (~500-line cap).
package memory

import (
	"context"
	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

func (p *ConsolidationPipeline) Phase0MarkDerivableStale(ctx context.Context, store *db.Store) int {
	// Single source of truth shared with ingestion-time skipping, so existing
	// ephemeral-tool memories are marked stale using the same list that prevents
	// new ones (no drift between the two paths).
	derivableToolNames := DerivableToolNames()

	marked := 0
	for _, toolName := range derivableToolNames {
		pattern := toolName + ":%"
		res, err := store.ExecContext(ctx,
			`UPDATE episodic_memory SET memory_state = 'stale', state_reason = 'derivable tool output'
			 WHERE memory_state = 'active' AND classification = 'tool_event'
			 AND content LIKE ?`, pattern)
		if err != nil {
			log.Warn().Err(err).Str("tool", toolName).Msg("consolidation: phase0 mark derivable failed")
			continue
		}
		n, _ := res.RowsAffected()
		marked += int(n)
	}
	return marked
}

// Phase2ObsidianVaultScan indexes vault notes from the configured Obsidian vault
// path and cleans up index entries for notes that have been deleted from the vault.
// This bridges external knowledge management with the memory system.
func (p *ConsolidationPipeline) Phase2ObsidianVaultScan(ctx context.Context, store *db.Store) int {
	cur := p.curation()
	// Count orphaned vault index entries (vault notes that no longer exist).
	// Vault entries are tracked in memory_index with source_table = 'obsidian'.
	res, err := store.ExecContext(ctx,
		`UPDATE memory_index SET confidence = 0.0
		 WHERE source_table = 'obsidian'
		 AND last_verified IS NOT NULL
		 AND julianday('now') - julianday(last_verified) > ?`, cur.ObsidianStaleDays)
	if err != nil {
		log.Debug().Err(err).Msg("consolidation: obsidian stale index decay skipped")
		return 0
	}
	n, _ := res.RowsAffected()

	// Clean up zero-confidence obsidian entries.
	res2, err := store.ExecContext(ctx,
		`DELETE FROM memory_index
		 WHERE source_table = 'obsidian' AND confidence <= 0.0`)
	if err != nil {
		log.Debug().Err(err).Msg("consolidation: obsidian orphan cleanup failed")
	} else {
		n2, _ := res2.RowsAffected()
		n += n2
	}
	return int(n)
}

// Phase4TierStateSync synchronizes memory index confidence scores with tier
// lifecycle signals. When an entry's source has been promoted, pruned, or
// deduped, the index confidence should reflect that state change.
func (p *ConsolidationPipeline) Phase4TierStateSync(ctx context.Context, store *db.Store) int {
	cur := p.curation()
	synced := 0

	// Sync episodic entries: if source is not active, lower index confidence.
	res, err := store.ExecContext(ctx,
		`UPDATE memory_index SET confidence = ?
		 WHERE source_table = 'episodic_memory'
		 AND source_id IN (
			SELECT id FROM episodic_memory WHERE memory_state IN ('stale', 'deduped', 'pruned', 'promoted')
		 )
		 AND confidence > ?`, cur.TierSyncDemotedConfidence, cur.TierSyncDemotedConfidence)
	if err == nil {
		n, _ := res.RowsAffected()
		synced += int(n)
	}

	// Sync semantic entries.
	res, err = store.ExecContext(ctx,
		`UPDATE memory_index SET confidence = ?
		 WHERE source_table = 'semantic_memory'
		 AND source_id IN (
			SELECT id FROM semantic_memory WHERE memory_state IN ('stale', 'deduped', 'pruned')
		 )
		 AND confidence > ?`, cur.TierSyncDemotedConfidence, cur.TierSyncDemotedConfidence)
	if err == nil {
		n, _ := res.RowsAffected()
		synced += int(n)
	}

	// Boost confidence for recently verified active entries.
	res, err = store.ExecContext(ctx,
		`UPDATE memory_index SET confidence = MIN(1.0, confidence + ?)
		 WHERE source_table = 'semantic_memory'
		 AND source_id IN (
			SELECT id FROM semantic_memory
			WHERE memory_state = 'active' AND confidence > ?
			AND julianday('now') - julianday(updated_at) < ?
		 )
		 AND confidence < 1.0`, cur.TierSyncBoostStep, cur.TierSyncBoostMinConfidence, cur.TierSyncBoostAgeDays)
	if err == nil {
		n, _ := res.RowsAffected()
		synced += int(n)
	}

	return synced
}

// phaseSkillsConfidenceSync synchronizes confidence scores in procedural_memory
// and learned_skills tables. Procedural entries with >80% failure rate get
// confidence floored to 0.1. Learned skills get confidence = max(0.1, priority/100).
func (p *ConsolidationPipeline) phaseSkillsConfidenceSync(ctx context.Context, store *db.Store) int {
	synced := 0

	// Procedural memory: if failure_count > success_count * 4 (>80% failure), floor confidence.
	res, err := store.ExecContext(ctx,
		`UPDATE procedural_memory SET confidence = 0.1
		 WHERE memory_state = 'active'
		 AND failure_count > success_count * 4
		 AND confidence > 0.1`)
	if err == nil {
		n, _ := res.RowsAffected()
		synced += int(n)
	} else {
		log.Debug().Err(err).Msg("consolidation: procedural confidence sync skipped (table may not exist)")
	}

	// Learned skills: sync confidence = max(0.1, priority / 100.0).
	res, err = store.ExecContext(ctx,
		`UPDATE learned_skills SET confidence = MAX(0.1, CAST(priority AS REAL) / 100.0)
		 WHERE ABS(confidence - MAX(0.1, CAST(priority AS REAL) / 100.0)) > 0.001`)
	if err == nil {
		n, _ := res.RowsAffected()
		synced += int(n)
	} else {
		log.Debug().Err(err).Msg("consolidation: learned_skills confidence sync skipped (table may not exist)")
	}

	return synced
}
