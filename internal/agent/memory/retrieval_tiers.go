package memory

import (
	"context"
	"database/sql"
	"fmt"
	"kopos/internal/db"
)

// semanticAuthority returns the (is_canonical, authority_score) pair for a
// semantic_memory row given its persisted canonical flag and confidence.
//
// Milestone 3 follow-on: canonical is now a caller-asserted persisted flag
// (see internal/db/migrations/047_policy_ingestion.sql and
// Manager.IngestPolicyDocument). The inference-by-substring path the old
// implementation used is gone — authority is an explicit claim backed by
// provenance, never a guess from how a row happens to be named.
//
// The authority floor of 0.85 for canonical rows is retained: even a
// barely-indexed canonical doc should rank above generic high-confidence
// non-canonical entries so policy queries find the authoritative source
// first.
func semanticAuthority(isCanonical bool, confidence float64) (bool, float64) {
	score := confidence
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	if isCanonical && score < 0.85 {
		score = 0.85
	}
	return isCanonical, score
}

func semanticSourceLabel(category, key string) string {
	if category == "" {
		return key
	}
	if key == "" {
		return category
	}
	return category + "/" + key
}

func relationshipSourceLabel(entityName, entityID string) string {
	if entityName == "" {
		return entityID
	}
	if entityID == "" {
		return entityName
	}
	return entityName + "/" + entityID
}

func knowledgeFactSourceLabel(subject, relation, object string) string {
	return subject + " " + relation + " " + object
}

// Retrieval-tier graph types are aliases for the exported KnowledgeGraph API
// types in graph.go. The alias keeps retrieval code readable while reusing
// one authoritative graph representation for the whole memory package.
type graphFactRow = GraphFactRow
type graphEdge = GraphEdge

type graphTraversalIntent int

const (
	graphTraversalDirect graphTraversalIntent = iota
	graphTraversalExpand
	graphTraversalImpact
	graphTraversalPath
)

// retrieveSemanticEvidence fetches semantic memory with richer provenance preserved.
//
// M3.2 / PAR-014: HybridSearch is the primary semantic read path. When the
// blended hybrid leg returns zero semantic candidates for a real search query,
// semantic retrieval now falls back to a tier-scoped FTS query over an
// enriched semantic FTS corpus (category + key + value), not a residual LIKE
// safety net. The unfiltered "newest 20" branch is retained for the no-query /
// non-search browse path (mode=Recency or empty query) and is not classified
// as a fallback — it is the intended browse behavior.
//
// Trace annotation: every hybrid-mode semantic search emits
// "retrieval.path.semantic" = "fts" | "like_fallback" | "empty".
// Semantic retrieval no longer uses RetrievalPathLikeFallback; that label is
// still valid for other tiers that intentionally retain a LIKE safety net.
func (mr *Retriever) retrieveSemanticEvidence(ctx context.Context, query string, mode RetrievalMode, budgetTokens int) []Evidence {
	maxChars := budgetTokens * mr.charsPerToken
	used := 0
	appendEvidence := func(dst []Evidence, ev Evidence) []Evidence {
		if ev.Content == "" {
			return dst
		}
		if used+len(ev.Content) > maxChars {
			return dst
		}
		used += len(ev.Content)
		return append(dst, ev)
	}

	var evidence []Evidence
	seen := make(map[string]struct{})
	isHybridMode := mode == RetrievalHybrid || mode == RetrievalSemantic || mode == RetrievalANN
	isSearch := query != ""

	if isHybridMode && isSearch {
		if hybrid, done := mr.semanticHybridLeg(ctx, query, mode, seen, appendEvidence); done {
			return hybrid
		}
	}

	var rows *sql.Rows
	var err error
	if isSearch {
		ftsQuery := mr.ftsQuery(ctx, query)
		if ftsQuery != "" {
			scopeSQL, scopeArgs := scopeClause(ctx, "semantic_memory", "sm")
			rows, err = mr.store.QueryContext(ctx,
				`SELECT sm.id, sm.category, sm.key, sm.value, sm.confidence,
				        julianday('now') - julianday(sm.updated_at) AS age_days,
				        sm.is_canonical, sm.source_label
				   FROM memory_fts fts
				   JOIN semantic_memory sm ON sm.id = fts.source_id
				  WHERE fts.source_table = 'semantic_memory'
				    AND memory_fts MATCH ?
				    AND sm.memory_state = 'active'`+scopeSQL+`
				  ORDER BY bm25(memory_fts), sm.is_canonical DESC, sm.confidence DESC, sm.updated_at DESC
				  LIMIT ?`,
				withLimit(append([]any{ftsQuery}, scopeArgs...), mr.config.Settings.CandidateLimit)...)
		}
	}
	if err != nil || rows == nil {
		scopeSQL, scopeArgs := scopeClause(ctx, "semantic_memory", "semantic_memory")
		rows, err = mr.store.QueryContext(ctx,
			`SELECT id, category, key, value, confidence,
			        julianday('now') - julianday(updated_at) AS age_days,
			        is_canonical, source_label
			   FROM semantic_memory
			  WHERE memory_state = 'active'`+scopeSQL+`
			  ORDER BY is_canonical DESC, confidence DESC, updated_at DESC LIMIT ?`,
			withLimit(scopeArgs, mr.config.Settings.CandidateLimit)...)
	}
	if err != nil {
		if isHybridMode && isSearch {
			annotateRetrievalPath(ctx, RetrievalTierSemantic, RetrievalPathEmpty)
		}
		return nil
	}
	defer func() { _ = rows.Close() }()

	evidence, ftsFallbackProduced := scanSemanticFallbackRows(rows, mode, seen, evidence, appendEvidence)

	if isHybridMode && isSearch {
		switch {
		case ftsFallbackProduced > 0:
			annotateRetrievalPath(ctx, RetrievalTierSemantic, RetrievalPathFTS)
		default:
			annotateRetrievalPath(ctx, RetrievalTierSemantic, RetrievalPathEmpty)
		}
	}
	return evidence
}

// semanticHybridLeg runs the BM25+vector hybrid search for the semantic tier.
// It returns the collected evidence and done=true when the leg produced rows
// (the caller should return immediately); done=false signals the caller to fall
// through to the FTS fallback. It records seen ids and annotates the retrieval
// path when it produces evidence.
func (mr *Retriever) semanticHybridLeg(ctx context.Context, query string, mode RetrievalMode, seen map[string]struct{}, appendEvidence func([]Evidence, Evidence) []Evidence) ([]Evidence, bool) {
	weight := mr.config.HybridWeight
	if weight <= 0 {
		weight = AdaptiveHybridWeight(mr.estimateCorpusSize(ctx))
	}
	if mode == RetrievalSemantic || mode == RetrievalANN {
		weight = 1.0
	}
	// The principal's facts and the facts from outside text are searched as two pools, so the
	// larger cannot take every place (db.SearchPool). The tier fills its budget in this order, so
	// the union is ranked by score, the outside rows at memory.outside_rank_weight: placing one pool
	// first would give it the whole budget.
	results := mergePoolsByScore(
		mr.hybridSearch(ctx, query, db.SearchPool{Layer: "semantic_memory", Source: db.PoolOwn}, mr.config.Settings.CandidateLimit, weight),
		scaleSimilarity(mr.hybridSearch(ctx, query, db.SearchPool{Layer: "semantic_memory", Source: db.PoolOutside}, mr.config.Settings.CandidateLimit, weight),
			mr.config.Settings.OutsideRankWeight))
	var evidence []Evidence
	var ftsHits int
	for _, hr := range results {
		if hr.SourceTable != "semantic_memory" {
			continue
		}
		var (
			id             string
			category       string
			key            string
			value          string
			confidence     float64
			ageDays        float64
			isCanonicalCol sql.NullInt64
			sourceLabelCol sql.NullString
		)
		scopeSQL, scopeArgs := scopeClause(ctx, "semantic_memory", "semantic_memory")
		err := mr.store.QueryRowContext(ctx,
			`SELECT id, category, key, value, confidence,
			        julianday('now') - julianday(updated_at),
			        is_canonical, source_label
			   FROM semantic_memory
			  WHERE id = ? AND memory_state = 'active'`+scopeSQL,
			append([]any{hr.SourceID}, scopeArgs...)...).Scan(&id, &category, &key, &value, &confidence, &ageDays, &isCanonicalCol, &sourceLabelCol)
		if err != nil {
			continue
		}
		seen[id] = struct{}{}
		if hr.FTSScore > 0 {
			ftsHits++
		}
		persistedCanonical := isCanonicalCol.Valid && isCanonicalCol.Int64 != 0
		isCanonical, authority := semanticAuthority(persistedCanonical, confidence)
		label := semanticSourceLabel(category, key)
		if sourceLabelCol.Valid && sourceLabelCol.String != "" {
			label = sourceLabelCol.String
		}
		evidence = appendEvidence(evidence, Evidence{
			Content:        fmt.Sprintf("[%s] %s: %s", category, key, value),
			SourceTier:     TierSemantic,
			SourceID:       id,
			SourceTable:    "semantic_memory",
			SourceLabel:    label,
			SourceCategory: category,
			Score:          hr.Similarity,
			FTSScore:       hr.FTSScore,
			AgeDays:        ageDays,
			IsCanonical:    isCanonical,
			AuthorityScore: authority,
			RetrievalMode:  mode.String(),
		})
	}
	if len(evidence) > 0 {
		annotateRetrievalPath(ctx, RetrievalTierSemantic, classifyFTSPath(ftsHits))
		return evidence, true
	}
	// Hybrid produced zero semantic rows for this tier — fall through to the
	// semantic-tier FTS fallback so we can preserve semantic key/category
	// lookup without using heuristic SQL.
	return nil, false
}

// scanSemanticFallbackRows scans the FTS-fallback (or unfiltered) semantic rows,
// skipping ids already seen by the hybrid leg, and returns the appended
// evidence plus the count of rows that actually fit within budget.
func scanSemanticFallbackRows(rows *sql.Rows, mode RetrievalMode, seen map[string]struct{}, evidence []Evidence, appendEvidence func([]Evidence, Evidence) []Evidence) ([]Evidence, int) {
	ftsFallbackProduced := 0
	for rows.Next() {
		var (
			id             string
			category       string
			key            string
			value          string
			confidence     float64
			ageDays        float64
			isCanonicalCol sql.NullInt64
			sourceLabelCol sql.NullString
		)
		if rows.Scan(&id, &category, &key, &value, &confidence, &ageDays, &isCanonicalCol, &sourceLabelCol) != nil {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		persistedCanonical := isCanonicalCol.Valid && isCanonicalCol.Int64 != 0
		isCanonical, authority := semanticAuthority(persistedCanonical, confidence)
		label := semanticSourceLabel(category, key)
		if sourceLabelCol.Valid && sourceLabelCol.String != "" {
			label = sourceLabelCol.String
		}
		before := len(evidence)
		evidence = appendEvidence(evidence, Evidence{
			Content:        fmt.Sprintf("[%s] %s: %s", category, key, value),
			SourceTier:     TierSemantic,
			SourceID:       id,
			SourceTable:    "semantic_memory",
			SourceLabel:    label,
			SourceCategory: category,
			Score:          confidence,
			AgeDays:        ageDays,
			IsCanonical:    isCanonical,
			AuthorityScore: authority,
			RetrievalMode:  mode.String(),
		})
		if len(evidence) > before {
			ftsFallbackProduced++
		}
	}
	return evidence, ftsFallbackProduced
}

// retrieveSemanticMemory was removed in v1.0.6 — callers use
// retrieveSemanticEvidence() directly to preserve provenance metadata
// (source, age, authority) instead of flattening to "- content\n" lines.

// retrieveProceduralMemory formats procedural memory for a query. Rich
// workflows (category='workflow') are surfaced first — they carry steps,
// preconditions, error modes, and context tags. Bare tool statistics
// (category='tool' or unset) follow when they match the question. A question
// that matches no procedure gets no procedural rows: the old browse fallback put
// the most-used tools into every memory band, whatever was asked (F7).
//
// M3.2: HybridSearch (FTS + vector) is the primary read path for both the
// workflow leg and the tool-stat leg. The residual LIKE block is kept as
// a safety net that only fires when the hybrid leg returns zero candidates
// for a real search query. Two trace annotations are emitted:
//
//	retrieval.path.workflow    — workflow-tier path classification
//	retrieval.path.procedural  — procedural-tier path classification
//
// The workflow annotation comes from findWorkflowsHybrid; the procedural
// annotation is emitted by this function based on which leg produced the
// tool-stat rows.
//
// learned_skills (Part 2) is intentionally out of M3.2 scope — it has no
// FTS coverage today and the dev spec defers it to a later milestone, so
// its retrieval shape is unchanged.
