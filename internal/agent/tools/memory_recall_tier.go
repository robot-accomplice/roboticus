// memory_recall_tier.go holds the tier-priority fill of the recall index listing. Code
// organization: part of package tools, split from memory_recall.go (file-size ceiling).
package tools

import (
	"context"

	"roboticus/internal/db"
)

// appendTierPriorityIndexEntries fills remaining slots with tier-priority top-N
// (Rust parity: top_entries), deduplicating against seen and capping at limit.
func appendTierPriorityIndexEntries(ctx context.Context, store *db.Store, limit int, seen map[string]struct{}, entries []memoryIndexEntry) []memoryIndexEntry {
	remaining := limit - len(entries)
	if remaining <= 0 {
		return entries
	}
	tierScope, tierArgs := scopeSQLForIndexed(ctx, "memory_index.source_table", "memory_index.source_id")
	rows, err := store.QueryContext(ctx,
		`SELECT id, source_table, source_id, summary, COALESCE(category, ''), `+memoryProvenanceSelect("memory_index")+` FROM memory_index
		 WHERE confidence > 0.1
		   AND source_table != 'system'
		   `+activeMemoryIndexSourceFilter("memory_index")+toolNoiseFilter()+tierScope+`
		 ORDER BY
		   CASE source_table
		     WHEN 'semantic_memory' THEN 1
		     WHEN 'semantic' THEN 1
		     WHEN 'knowledge_facts' THEN 2
		     WHEN 'learned_skills' THEN 3
		     WHEN 'relationship_memory' THEN 4
		     WHEN 'procedural_memory' THEN 5
		     WHEN 'obsidian' THEN 6
		     WHEN 'episodic_memory' THEN 7
		     WHEN 'episodic' THEN 7
		     ELSE 8
		   END,
		   confidence DESC, created_at DESC
		 LIMIT ?`, append(tierArgs, remaining+10)...) // fetch extra to account for dedup
	if err == nil {
		for rows.Next() {
			var e memoryIndexEntry
			if rows.Scan(&e.id, &e.table, &e.sourceID, &e.summary, &e.category, &e.provenance) != nil {
				continue
			}
			if _, dup := seen[e.id]; !dup {
				seen[e.id] = struct{}{}
				entries = append(entries, e)
				if len(entries) >= limit {
					break
				}
			}
		}
		_ = rows.Close()
	}
	return entries
}
