package memory

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
	"kopos/internal/llm"
)

// retrieveEpisodic fetches from episodic_memory using a union strategy:
// 1. HybridSearch (BM25 + vector, deduplicated) for query-relevant results
// 2. Recency results (recent, any content)
// Re-ranked with temporal decay + adaptive hybrid weight.
type episodicCandidate struct {
	id      string
	content string
	ageDays float64
	fts     float64 // keyword strength, db.KeywordStrength of the row; 0 = no keyword leg found it
	vec     float64 // cosine to the query (vector leg); 0 = no vector leg found it
}

func (mr *Retriever) retrieveEpisodic(ctx context.Context, query string, queryEmbed []float32, budgetTokens int, corpusSize int) string {
	text, _ := mr.retrieveEpisodicRefs(ctx, query, queryEmbed, budgetTokens, corpusSize)
	return text
}

// retrieveEpisodicRefs is retrieveEpisodic plus the row ids of the rendered lines, in order.
func (mr *Retriever) retrieveEpisodicRefs(ctx context.Context, query string, queryEmbed []float32, budgetTokens int, corpusSize int) (string, []string) {
	maxChars := budgetTokens * mr.charsPerToken

	// Effective hybrid weight: config override takes precedence over adaptive.
	hybridWeight := mr.effectiveHybridWeight(corpusSize)

	candidates := mr.gatherEpisodicCandidates(ctx, query, queryEmbed, hybridWeight)
	if len(candidates) == 0 {
		return "", nil
	}

	return mr.rankAndRenderEpisodicIDs(ctx, candidates, queryEmbed, hybridWeight, maxChars)
}

// effectiveHybridWeight resolves the BM25/vector blend: a positive config
// override takes precedence over the corpus-size-adaptive default.
func (mr *Retriever) effectiveHybridWeight(corpusSize int) float64 {
	if mr.config.HybridWeight > 0 {
		return mr.config.HybridWeight // manual override from config
	}
	return AdaptiveHybridWeight(corpusSize)
}

// gatherEpisodicCandidates collects query-relevant (hybrid/FTS) and recent
// episodic memories, deduplicated by id.
func (mr *Retriever) gatherEpisodicCandidates(ctx context.Context, query string, queryEmbed []float32, hybridWeight float64) []episodicCandidate {
	seen := make(map[string]struct{})
	var candidates []episodicCandidate

	// Leg 1: HybridSearch — BM25 + vector, deduplicated, query-relevant.
	if query != "" {
		hybridResults := mr.searchTier(ctx, query, "episodic_memory", mr.config.Settings.CandidateLimit, hybridWeight)
		if len(hybridResults) > 0 {
			// Batch the content+age lookup into one IN-list query instead of one
			// QueryRow per hybrid result (was an N+1 of up to 20 round-trips/turn).
			episodicIDs := make([]string, 0, len(hybridResults))
			for _, hr := range hybridResults {
				if hr.SourceTable == "episodic_memory" {
					episodicIDs = append(episodicIDs, hr.SourceID)
				}
			}
			rows := mr.loadEpisodicContentAges(ctx, episodicIDs, mr.vectorLegStates()...)
			for _, hr := range hybridResults {
				if hr.SourceTable != "episodic_memory" {
					continue
				}
				row, ok := rows[hr.SourceID]
				if !ok {
					continue // inactive or not found
				}
				seen[hr.SourceID] = struct{}{}
				candidates = append(candidates, episodicCandidate{
					id:      hr.SourceID,
					content: row.content,
					ageDays: row.ageDays,
					fts:     keywordStrengthOf(hr),
					vec:     hr.Cosine,
				})
			}
		}

		// Fallback: if HybridSearch returned no episodic results (e.g., no FTS
		// matches and no vector index), try direct FTS5 join as before.
		if len(candidates) == 0 {
			ftsQuery := mr.ftsQuery(ctx, query)
			if ftsQuery != "" {
				scopeSQL, scopeArgs := scopeClause(ctx, "episodic_memory", "em")
				rows, err := mr.store.QueryContext(ctx,
					`SELECT em.id, em.content, julianday('now') - julianday(em.created_at) as age_days, bm25(memory_fts)
					 FROM memory_fts fts
					 JOIN episodic_memory em ON em.id = fts.source_id
					 WHERE fts.source_table = 'episodic_memory'
					   AND memory_fts MATCH ?
					   AND em.memory_state = 'active'`+scopeSQL+mr.ftsRankOrder()+`
					 LIMIT ?`, withLimit(append([]any{ftsQuery}, scopeArgs...), mr.config.Settings.CandidateLimit)...)
				if err != nil {
					log.Debug().Err(err).Str("fts_query", ftsQuery).Msg("episodic FTS fallback failed")
				} else {
					for rows.Next() {
						var c episodicCandidate
						var bm25 float64
						if rows.Scan(&c.id, &c.content, &c.ageDays, &bm25) != nil {
							continue
						}
						c.fts = db.KeywordStrength(bm25)
						seen[c.id] = struct{}{}
						candidates = append(candidates, c)
					}
					_ = rows.Close()
				}
			}
		}
	}

	// Leg 2: Recency — recent memories regardless of query match.
	{
		scopeSQL, scopeArgs := scopeClause(ctx, "episodic_memory", "episodic_memory")
		rows, err := mr.store.QueryContext(ctx,
			`SELECT id, content, julianday('now') - julianday(created_at) as age_days
			 FROM episodic_memory WHERE memory_state = 'active'`+scopeSQL+`
			 ORDER BY created_at DESC LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.CandidateLimit)...)
		if err == nil {
			for rows.Next() {
				var c episodicCandidate
				if rows.Scan(&c.id, &c.content, &c.ageDays) != nil {
					continue
				}
				if _, dup := seen[c.id]; dup {
					continue
				}
				seen[c.id] = struct{}{}
				candidates = append(candidates, c)
			}
			_ = rows.Close()
		}
	}

	// Leg 3a: query-relevant DURABLE recall — FIRST-CLASS, always runs. Content
	// promoted (consolidated) out of episodic is ~80% of the store and was previously
	// ignored entirely by the active-only legs. Promotion means "we learned to always
	// recall this", so a query-relevant promoted memory is a normal recall candidate,
	// not a last resort. Returning it as evidence also re-contacts it (MarkContacted),
	// which resets its cold-demotion clock — so recalling durable memory keeps it alive.
	if query != "" {
		if ftsQuery := mr.ftsQuery(ctx, query); ftsQuery != "" {
			scopeSQL, scopeArgs := scopeClause(ctx, "episodic_memory", "em")
			rows, err := mr.store.QueryContext(ctx,
				`SELECT em.id, em.content, julianday('now') - julianday(em.created_at) as age_days, bm25(memory_fts)
				 FROM memory_fts fts
				 JOIN episodic_memory em ON em.id = fts.source_id
				 WHERE fts.source_table = 'episodic_memory'
				   AND memory_fts MATCH ?
				   AND em.memory_state = 'promoted'`+scopeSQL+mr.ftsRankOrder()+`
				 LIMIT ?`, withLimit(append([]any{ftsQuery}, scopeArgs...), mr.config.Settings.CandidateLimit)...)
			if err == nil {
				for rows.Next() {
					var c episodicCandidate
					var bm25 float64
					if rows.Scan(&c.id, &c.content, &c.ageDays, &bm25) != nil {
						continue
					}
					if _, dup := seen[c.id]; dup {
						continue
					}
					c.fts = db.KeywordStrength(bm25)
					seen[c.id] = struct{}{}
					candidates = append(candidates, c)
				}
				_ = rows.Close()
			}
		}
	}

	// Leg 3b: recency over promoted — last-resort only. When nothing else matched,
	// recover recent CONSOLIDATED memory so "what do you remember?" answers instead of
	// denying, rather than returning empty against a full store.
	if len(candidates) == 0 {
		scopeSQL, scopeArgs := scopeClause(ctx, "episodic_memory", "episodic_memory")
		rows, err := mr.store.QueryContext(ctx,
			`SELECT id, content, julianday('now') - julianday(created_at) as age_days
			 FROM episodic_memory WHERE memory_state = 'promoted'`+scopeSQL+`
			 ORDER BY created_at DESC LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.CandidateLimit)...)
		if err == nil {
			for rows.Next() {
				var c episodicCandidate
				if rows.Scan(&c.id, &c.content, &c.ageDays) != nil {
					continue
				}
				if _, dup := seen[c.id]; dup {
					continue
				}
				seen[c.id] = struct{}{}
				candidates = append(candidates, c)
			}
			_ = rows.Close()
		}
	}

	return candidates
}

// rankAndRenderEpisodic scores candidates by blending temporal decay, FTS
// relevance, and precomputed embedding similarity, then renders the
// budget-bounded result.
func (mr *Retriever) rankAndRenderEpisodic(ctx context.Context, candidates []episodicCandidate, queryEmbed []float32, hybridWeight float64, maxChars int) string {
	text, _ := mr.rankAndRenderEpisodicIDs(ctx, candidates, queryEmbed, hybridWeight, maxChars)
	return text
}

// rankAndRenderEpisodicIDs is rankAndRenderEpisodic plus the row id of each emitted line, in
// emitted order, so the scope boost can find the row behind each line.
func (mr *Retriever) rankAndRenderEpisodicIDs(ctx context.Context, candidates []episodicCandidate, queryEmbed []float32, hybridWeight float64, maxChars int) (string, []string) {
	// Pre-load stored embeddings for re-ranking (single bulk query). Only vectors from the
	// query's embedding model may rank against it (KOP-417).
	storedEmbeds := make(map[string][]float32)
	if queryEmbed != nil && mr.store != nil && mr.embedClient != nil {
		ids := make([]string, len(candidates))
		for i, c := range candidates {
			ids[i] = c.id
		}
		storedEmbeds = mr.loadStoredEmbeddings(ctx, "episodic_memory", mr.embedClient.CurrentEmbeddingVersion(), ids)
	}

	type scored struct {
		id      string
		content string
		score   float64
	}
	entries := make([]scored, 0, len(candidates))
	ids := make([]string, 0, len(candidates))
	relevance := mr.episodicRelevance(candidates, hybridWeight)
	for i, c := range candidates {
		score := scoreEpisodicCandidate(c.ageDays, relevance[i], mr.config)
		if w, ok := timeWindowFromContext(ctx); ok {
			score = scoreEpisodicCandidateIn(w, c.ageDays, relevance[i])
		}

		// Blend with precomputed embedding similarity (no API calls), for a search whose relevance
		// does not already hold the vector leg. C3 and C4 count it in episodicRelevance; a second
		// blend counted it twice, and on flat cosines it outranked the best keyword match.
		if queryEmbed != nil && !mr.relevanceHasVector() {
			if textEmbed, ok := storedEmbeds[c.id]; ok {
				sim := llm.CosineSimilarity(queryEmbed, textEmbed)
				score = (1-hybridWeight)*score + hybridWeight*sim
			}
		}

		entries = append(entries, scored{id: c.id, content: c.content, score: score})
		ids = append(ids, c.id)
	}

	// Sort by score descending.
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].score > entries[j].score
	})

	// Cluster-aware diversity (kg-clusters slice 2): when memories are clustered, cap how many of
	// the top results may come from a single cluster, so recall spans topics instead of over-
	// representing one dense cluster. Degrade-not-regress: absent cluster ids (no clustering run
	// yet) leave clusterOf empty, the cap never binds, and the output is byte-identical to before.
	var clusterOf map[string]string
	if mr.store != nil {
		clusterOf = mr.store.ClusterIDsFor(ctx, "episodic_memory", ids)
	}

	var b strings.Builder
	var emitted []string
	used := 0
	perCluster := map[string]int{}
	emit := func(e scored) {
		fmt.Fprintf(&b, "- (sim=%.2f) %s\n", e.score, e.content)
		used += len(e.content)
		emitted = append(emitted, e.id)
	}
	// Pass 1: fill the budget in score order, but skip a candidate whose cluster already hit the
	// diversity cap (deferring it to pass 2 so no budget is wasted).
	var deferred []scored
	for _, e := range entries {
		if used+len(e.content) > maxChars {
			continue // a row over the rest of the budget is skipped; smaller ones may still fit
		}
		if cid := clusterOf[e.id]; cid != "" && perCluster[cid] >= episodicClusterDiversityCap {
			deferred = append(deferred, e)
			continue
		}
		emit(e)
		if cid := clusterOf[e.id]; cid != "" {
			perCluster[cid]++
		}
	}
	// Pass 2: use any remaining budget on the deferred (cap relaxed) — diversity is a preference,
	// never a reason to under-fill the recall budget.
	for _, e := range deferred {
		if used+len(e.content) > maxChars {
			continue // a row over the rest of the budget is skipped; smaller ones may still fit
		}
		emit(e)
	}
	return b.String(), emitted
}

// episodicClusterDiversityCap bounds how many of the top episodic results may come from one
// knowledge-graph cluster before others are preferred, so recall spans topics.
const episodicClusterDiversityCap = 3

// Episodic score weights. WHY (live trace 2026-12-09): the old score was the age decay plus a flat
// 0.4 for any keyword hit, capped at 1.0, so every recent hit scored 1.00 and keyword relevance was
// lost. Relevance now leads and age orders records of equal relevance (record age is part of
// pertinence). The weights sum to 1, so the score stays in [0, 1] for the fuser and the reranker.
const (
	episodicRelevanceWeight = 0.6
	episodicRecencyWeight   = 0.4
)

// scoreEpisodicCandidate scores an episodic memory from its age and its keyword relevance, where
// relevance is its bm25 score relative to the best keyword hit of the query (0 when no keyword leg
// found it). An old keyword match outranks a recent row that does not match the question.
func scoreEpisodicCandidate(ageDays, relevance float64, cfg RetrievalConfig) float64 {
	decay := math.Pow(0.5, ageDays/cfg.EpisodicHalfLife)
	if decay < cfg.DecayFloor {
		decay = cfg.DecayFloor
	}
	return episodicRecencyWeight*decay + episodicRelevanceWeight*relevance
}

// loadStoredEmbeddings bulk-loads precomputed embeddings from the embeddings table
// for the given source IDs. Returns a map of sourceID → embedding vector.
// episodicContentAge holds the batch-loaded content + age (in days) for an
// episodic row.
type episodicContentAge struct {
	content string
	ageDays float64
}

// loadEpisodicContentAges batch-loads content + age-in-days for active episodic
// rows by id, replacing a per-result QueryRow (an N+1 of up to 20 round-trips
// per turn) with a single IN-list query. Inactive/absent ids are simply missing
// from the returned map.
func (mr *Retriever) loadEpisodicContentAges(ctx context.Context, ids []string, states ...string) map[string]episodicContentAge {
	if len(states) == 0 {
		states = []string{"active"}
	}
	result := make(map[string]episodicContentAge, len(ids))
	if len(ids) == 0 || mr.store == nil {
		return result
	}

	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}

	scopeSQL, scopeArgs := scopeClause(ctx, "episodic_memory", "episodic_memory")
	args = append(args, scopeArgs...)
	q := fmt.Sprintf(
		`SELECT id, content, julianday('now') - julianday(created_at)
		 FROM episodic_memory WHERE id IN (%s) AND memory_state IN ('%s')`,
		strings.Join(placeholders, ","), strings.Join(states, "','")) + scopeSQL

	rows, err := mr.store.QueryContext(ctx, q, args...)
	if err != nil {
		log.Debug().Err(err).Msg("loadEpisodicContentAges: query failed")
		return result
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id, content string
		var ageDays float64
		if rows.Scan(&id, &content, &ageDays) != nil {
			continue
		}
		result[id] = episodicContentAge{content: content, ageDays: ageDays}
	}
	return result
}

// loadStoredEmbeddings returns the stored vectors of ids that were written under embeddingVersion.
// A vector from another model is in another vector space, so its cosine against the query has no
// meaning.
func (mr *Retriever) loadStoredEmbeddings(ctx context.Context, sourceTable, embeddingVersion string, ids []string) map[string][]float32 {
	result := make(map[string][]float32, len(ids))
	if len(ids) == 0 || mr.store == nil {
		return result
	}

	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+2)
	args = append(args, sourceTable, embeddingVersion)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}

	q := fmt.Sprintf(
		`SELECT source_id, embedding_blob FROM embeddings
		 WHERE source_table = ? AND embedding_version = ? AND source_id IN (%s)
		 AND embedding_blob IS NOT NULL`,
		strings.Join(placeholders, ","))

	rows, err := mr.store.QueryContext(ctx, q, args...)
	if err != nil {
		log.Debug().Err(err).Msg("loadStoredEmbeddings: query failed")
		return result
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var sourceID string
		var blob []byte
		if rows.Scan(&sourceID, &blob) != nil {
			continue
		}
		vec := db.BlobToEmbedding(blob)
		if len(vec) > 0 {
			result[sourceID] = vec
		}
	}
	if len(result) == 0 && len(ids) > 0 {
		log.Warn().
			Int("candidate_count", len(ids)).
			Str("embedding_version", embeddingVersion).
			Str("source_table", sourceTable).
			Msg("episodic recall: embedding_version filter matched zero stored vectors; falling back to lexical order")
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("memory_embedding_version_filter_empty", "warn",
				"embedding_version filter matched zero stored vectors; semantic rerank skipped",
				fmt.Sprintf("None of the %d %s candidate(s) had a stored vector at embedding_version %q, so cosine rerank was skipped and recall fell back to lexical order.", len(ids), sourceTable, embeddingVersion),
				map[string]any{
					"candidate_count":   len(ids),
					"embedding_version": embeddingVersion,
					"source_table":      sourceTable,
				})
		}
	}
	return result
}
