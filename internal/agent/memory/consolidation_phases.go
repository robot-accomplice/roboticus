package memory

import (
	"context"
	"database/sql"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// phaseEmbeddingBackfill generates embeddings for memory entries that were stored
// before the embedding pipeline was connected. Processes up to 50 entries per run
// to stay within rate limits and avoid blocking consolidation.
func (p *ConsolidationPipeline) phaseEmbeddingBackfill(ctx context.Context, store *db.Store) int {
	if p.EmbedClient == nil || store == nil {
		return 0
	}

	// Current embedding scheme fingerprint: rows lacking a CURRENT-version
	// embedding (missing OR produced under a stale model/prefix/runtime) are
	// (re)embedded. This makes a prefix-scheme or ollama-runtime change
	// self-healing instead of silently mixing incompatible vectors.
	version := p.EmbedClient.CurrentEmbeddingVersion()
	batch := p.EmbeddingBackfillBatch
	if batch <= 0 {
		batch = defaultEmbeddingBackfillBatch
	}

	backfilled := 0
	// Backfill episodic entries lacking a current-version embedding.
	backfilled += p.backfillTierEmbeddings(ctx, store, "episodic_memory",
		`SELECT em.id, em.content FROM episodic_memory em
		 WHERE em.memory_state = 'active'
		 AND NOT EXISTS (SELECT 1 FROM embeddings e WHERE e.source_table = 'episodic_memory' AND e.source_id = em.id AND e.embedding_version = ?)
		 LIMIT ?`, version, batch)

	// Backfill semantic entries lacking a current-version embedding. A row embeds as "key: value",
	// except an extracted fact: its key is a hash of the sentence, which would only add noise to
	// the vector, so it embeds as its sentence (as the fact extraction bake-off measured it).
	// Numbered parameters: backfillTierEmbeddings passes the version first.
	backfilled += p.backfillTierEmbeddings(ctx, store, "semantic_memory", semanticBackfillQuery, version, factCategory, batch)

	if backfilled > 0 && p.SyncVectorIndex != nil {
		p.SyncVectorIndex(ctx)
	}
	return backfilled
}

func (p *ConsolidationPipeline) backfillTierEmbeddings(ctx context.Context, store *db.Store, sourceTable, query, version string, args ...any) int {
	rows, err := store.QueryContext(ctx, query, append([]any{version}, args...)...)
	if err != nil {
		log.Debug().Err(err).Str("tier", sourceTable).Msg("consolidation: embedding backfill query failed")
		return 0
	}
	// Materialize ids first so the per-row DELETE/INSERT below doesn't run while
	// the SELECT cursor is still open on the same connection.
	type pending struct{ id, content string }
	var todo []pending
	for rows.Next() {
		var pr pending
		if rows.Scan(&pr.id, &pr.content) != nil {
			continue
		}
		todo = append(todo, pr)
	}
	_ = rows.Close()

	count := 0
	for _, pr := range todo {
		vec, err := p.EmbedClient.EmbedSingle(ctx, pr.content, llm.TaskSearchDocument)
		if err != nil {
			log.Debug().Err(err).Str("id", pr.id).Msg("consolidation: embedding backfill embed failed")
			continue
		}
		if len(vec) == 0 {
			continue
		}
		// KOP-456: check before the DELETE, so a provider outage never removes the prior vector.
		if _, ok := p.EmbedClient.StorableVersion(vec); !ok {
			log.Warn().Str("source", sourceTable).Str("id", pr.id).Str("provider_version", version).
				Msg("consolidation: provider fell back to n-gram, backfill skipped; prior vector kept")
			continue
		}
		preview := safeUTF8Truncate(pr.content, 200)
		blob := db.EmbeddingToBlob(vec)
		// Replace any prior (possibly stale-version) vector for this entry so a
		// prefix/runtime change re-embeds in place rather than duplicating.
		if _, err := store.ExecContext(ctx,
			`DELETE FROM embeddings WHERE source_table = ? AND source_id = ?`, sourceTable, pr.id); err != nil {
			log.Debug().Err(err).Str("id", pr.id).Msg("consolidation: embedding backfill stale-delete failed")
			continue
		}
		_, err = store.ExecContext(ctx,
			`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			db.NewID(), sourceTable, pr.id, preview, blob, len(vec), version)
		if err != nil {
			log.Debug().Err(err).Str("id", pr.id).Msg("consolidation: embedding backfill insert failed")
			continue
		}
		count++
	}
	return count
}

// subjectSimilarity extracts the first few words (the "subject") of two texts
// and computes their Jaccard overlap. Used to distinguish contradictory facts
// (same subject, different predicate) from complementary facts (different subject).
func subjectSimilarity(a, b string, wordCount int) float64 {
	subjectA := extractSubjectN(a, wordCount)
	subjectB := extractSubjectN(b, wordCount)
	if len(subjectA) == 0 && len(subjectB) == 0 {
		return 1.0
	}
	return jaccardSimilarity(subjectA, subjectB)
}

// extractSubject returns the first N words of a text as the "subject" heuristic.
func extractSubjectN(text string, n int) string {
	if n <= 0 {
		n = core.DefaultCurationSubjectWordCount
	}
	words := strings.Fields(strings.ToLower(text))
	if len(words) > n {
		words = words[:n]
	}
	return strings.Join(words, " ")
}

// Consolidation thresholds (defaults live in core.DefaultCuration*).
const (
	// DedupJaccardThreshold is the minimum Jaccard similarity for within-tier dedup.
	DedupJaccardThreshold = core.DefaultCurationDedupJaccardThreshold

	// PromotionGroupThreshold is the minimum Jaccard similarity for grouping
	// episodic entries before promotion to semantic.
	PromotionGroupThreshold = core.DefaultCurationPromotionGroupThreshold
)

// Phase 1: Index backfill — scan episodic and semantic entries missing from memory_index.
func (p *ConsolidationPipeline) phaseIndexBackfill(ctx context.Context, store *db.Store) int {
	count := 0

	// Backfill episodic entries (check both legacy short and full names).
	rows, err := store.QueryContext(ctx,
		`SELECT em.id, em.content FROM episodic_memory em
		 WHERE em.memory_state = 'active'
		 AND NOT EXISTS (SELECT 1 FROM memory_index mi WHERE mi.source_table = 'episodic_memory' AND mi.source_id = em.id)`)
	if err != nil {
		log.Warn().Err(err).Msg("consolidation: index backfill episodic query failed")
		return count
	}
	count += p.indexRows(ctx, store, rows, "episodic_memory")

	// Backfill semantic entries (check both legacy short and full names).
	rows, err = store.QueryContext(ctx,
		`SELECT sm.id, sm.value FROM semantic_memory sm
		 WHERE sm.memory_state = 'active'
		 AND NOT EXISTS (SELECT 1 FROM memory_index mi WHERE mi.source_table = 'semantic_memory' AND mi.source_id = sm.id)`)
	if err != nil {
		log.Warn().Err(err).Msg("consolidation: index backfill semantic query failed")
		return count
	}
	count += p.indexRows(ctx, store, rows, "semantic_memory")

	rows, err = store.QueryContext(ctx,
		`SELECT kf.id, kf.subject || ' ' || kf.relation || ' ' || kf.object FROM knowledge_facts kf
		 WHERE NOT EXISTS (SELECT 1 FROM memory_index mi WHERE mi.source_table = 'knowledge_facts' AND mi.source_id = kf.id)`)
	if err != nil {
		log.Warn().Err(err).Msg("consolidation: index backfill knowledge_facts query failed")
		return count
	}
	count += p.indexRows(ctx, store, rows, "knowledge_facts")

	return count
}

func (p *ConsolidationPipeline) indexRows(ctx context.Context, store *db.Store, rows *sql.Rows, sourceTable string) int {
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var id, content string
		if rows.Scan(&id, &content) != nil {
			continue
		}
		// memory_index.summary must be valid UTF-8: a byte-slice truncation that
		// split a multi-byte rune corrupted this column and broke the Python MCP
		// sqlite reader and the memory-grounding persistence query.
		summary := safeUTF8Truncate(content, 200)
		_, err := store.ExecContext(ctx,
			`INSERT OR IGNORE INTO memory_index (id, source_table, source_id, summary)
			 VALUES (?, ?, ?, ?)`,
			db.NewID(), sourceTable, id, summary)
		if err != nil {
			log.Warn().Err(err).Str("source", sourceTable).Msg("consolidation: index insert failed")
			continue
		}
		count++
	}
	return count
}

// Phase 2: Within-tier Jaccard dedup — find duplicates within the same tier.
// Corrected from cross-tier to within-tier: dedup should only compare entries
// in the same memory table to avoid incorrectly merging complementary entries.
func (p *ConsolidationPipeline) phaseWithinTierDedup(ctx context.Context, store *db.Store) int {
	deduped := 0
	deduped += p.dedupWithinTier(ctx, store, "episodic")
	deduped += p.dedupWithinTier(ctx, store, "semantic")
	return deduped
}

// DedupBatchCap is the default maximum number of entries to process per tier per dedup run.
const DedupBatchCap = core.DefaultCurationDedupBatchCap

// dedupWithinTier uses MinHash/LSH for O(n) candidate generation followed by
// exact Jaccard verification. This replaces the previous O(n²) pairwise comparison.
func (p *ConsolidationPipeline) dedupWithinTier(ctx context.Context, store *db.Store, tier string) int {
	cur := p.curation()
	var rows *sql.Rows
	var err error

	switch tier {
	case "episodic":
		rows, err = store.QueryContext(ctx,
			`SELECT id, content, importance FROM episodic_memory
			 WHERE memory_state = 'active' ORDER BY created_at DESC LIMIT ?`, cur.DedupBatchCap)
	case "semantic":
		rows, err = store.QueryContext(ctx,
			`SELECT id, value, confidence FROM semantic_memory
			 WHERE memory_state = 'active' AND `+db.SemanticNotDurable+` ORDER BY updated_at DESC LIMIT ?`, cur.DedupBatchCap)
	default:
		return 0
	}
	if err != nil {
		return 0
	}
	defer func() { _ = rows.Close() }()

	var entries []dedupEntry
	for rows.Next() {
		var e dedupEntry
		if tier == "episodic" {
			var imp int
			if rows.Scan(&e.id, &e.content, &imp) == nil {
				e.score = float64(imp)
				entries = append(entries, e)
			}
		} else {
			if rows.Scan(&e.id, &e.content, &e.score) == nil {
				entries = append(entries, e)
			}
		}
	}
	_ = rows.Close()

	if len(entries) <= 1 {
		return 0
	}

	// Rows with different scope sets are never duplicates (see consolidation_scope.go). Dedup
	// deletes, so a lookup failure dedups nothing in this tier.
	scopeKeys, serr := dedupScopeKeys(ctx, store, tier, entries)
	if serr != nil {
		log.Warn().Err(serr).Str("tier", tier).Msg("consolidation: dedup skipped, scope sets unreadable")
		return 0
	}

	// Compute MinHash signatures for all entries.
	for i := range entries {
		entries[i].sig = MinHashSignature(entries[i].content, DefaultNumHashes)
	}

	// Find candidate pairs via LSH and verify with exact Jaccard.
	pairs := FindCandidatePairs(entries, cur.DedupJaccardThreshold, DefaultLSHBands)

	deduped := 0
	removed := make(map[string]bool)
	for _, cp := range pairs {
		a, b := entries[cp.i], entries[cp.j]
		if removed[a.id] || removed[b.id] {
			continue
		}
		if scopeKeys[a.id] != scopeKeys[b.id] {
			continue
		}
		// Keep the higher-scored entry, mark the other as deduped.
		loser, winner := b, a
		if a.score < b.score {
			loser, winner = a, b
		}
		// Preserve distinct load-bearing facts: two entries can exceed the Jaccard
		// threshold yet differ in a load-bearing token (port, version, id, path).
		// Deduping them would silently drop that fact — keep both when the loser
		// carries a load-bearing token the winner lacks.
		if hasDistinctLoadBearingToken(loser.content, winner.content) {
			continue
		}
		p.markDeduped(ctx, store, tier, loser.id)
		removed[loser.id] = true
		deduped++
	}
	return deduped
}

// hasDistinctLoadBearingToken reports whether loser carries a load-bearing token
// (number, version, id, path — see llm.IsLoadBearingToken) that winner does not, in
// which case the two are not true duplicates and deduping would silently drop a fact.
func hasDistinctLoadBearingToken(loser, winner string) bool {
	winnerTokens := make(map[string]struct{})
	for _, tok := range strings.Fields(strings.ToLower(winner)) {
		winnerTokens[tok] = struct{}{}
	}
	for _, tok := range strings.Fields(loser) {
		if !llm.IsLoadBearingToken(tok) {
			continue
		}
		if _, ok := winnerTokens[strings.ToLower(tok)]; !ok {
			return true
		}
	}
	return false
}

func (p *ConsolidationPipeline) markDeduped(ctx context.Context, store *db.Store, table, id string) {
	query := ""
	switch table {
	case "episodic":
		query = `UPDATE episodic_memory SET memory_state = 'deduped', state_reason = 'within-tier duplicate' WHERE id = ?`
	case "semantic":
		query = `UPDATE semantic_memory SET memory_state = 'deduped', state_reason = 'within-tier duplicate' WHERE id = ?`
	default:
		return
	}
	_, err := store.ExecContext(ctx, query, id)
	if err != nil {
		log.Warn().Err(err).Str("table", table).Msg("consolidation: dedup mark failed")
	}
}

// Phase 3: Episodic to Semantic promotion — find recurring themes in episodic memories.

// semanticBackfillQuery selects active semantic rows without a current-version embedding, and the
// text each embeds as. Parameters: ?1 embedding version, ?2 fact category, ?3 row limit.
const semanticBackfillQuery = `SELECT sm.id, CASE WHEN sm.category = ?2 THEN sm.value ELSE sm.key || ': ' || sm.value END FROM semantic_memory sm
		 WHERE sm.memory_state = 'active'
		 AND NOT EXISTS (SELECT 1 FROM embeddings e WHERE e.source_table = 'semantic_memory' AND e.source_id = sm.id AND e.embedding_version = ?1)
		 LIMIT ?3`
