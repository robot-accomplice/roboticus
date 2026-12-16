// Code organization: part of package memory, split from retrieval_tiers.go (~500-line cap).
package memory

import (
	"context"
	"database/sql"
	"fmt"
	"kopos/internal/db"
	"strings"
)

func (mr *Retriever) retrieveRelationshipMemory(ctx context.Context, query string, mode RetrievalMode, budgetTokens int) string {
	var b strings.Builder
	for _, ev := range mr.retrieveRelationshipEvidence(ctx, query, mode, budgetTokens) {
		b.WriteString("- ")
		b.WriteString(ev.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// retrieveRelationshipEvidence returns relationship evidence using the
// HybridSearch primary path with a LIKE safety net.
//
// M3.2: relationship_memory rows became FTS-discoverable in migration 048
// (the missing relationship_memory_fts_au UPDATE trigger was added there).
// HybridSearch is now the primary read path; the residual LIKE block only
// fires when the hybrid leg returns zero candidates for a real search query.
// The unfiltered "newest 20" branch is the no-search browse path and is
// retained unchanged.
//
// Trace annotation: emits "retrieval.path.relationship" when a search was
// attempted in a hybrid mode, with values fts | vector | hybrid |
// like_fallback | empty.
//
// The graph leg (retrieveKnowledgeFactEvidence) is annotated separately
// inside its own function — knowledge_facts is structurally different from
// the FTS-backed tiers and gets its own path classification later if needed.
func (mr *Retriever) retrieveRelationshipEvidence(ctx context.Context, query string, mode RetrievalMode, budgetTokens int) []Evidence {
	maxChars := budgetTokens * mr.charsPerToken
	used := 0
	appendEvidence := func(dst []Evidence, ev Evidence) []Evidence {
		if ev.Content == "" {
			return dst
		}
		ev = mr.withContactContext(ctx, ev)
		if used+len(ev.Content) > maxChars {
			return dst
		}
		used += len(ev.Content)
		return append(dst, ev)
	}

	var evidence []Evidence
	for _, ev := range mr.retrieveKnowledgeFactEvidence(ctx, query, mode, budgetTokens/2) {
		evidence = appendEvidence(evidence, ev)
	}
	for _, ev := range mr.placeEvidence(ctx, query, mode) {
		evidence = appendEvidence(evidence, ev)
	}

	isHybridMode := mode == RetrievalHybrid || mode == RetrievalSemantic || mode == RetrievalANN
	isSearch := query != "" && mode != RetrievalRecency
	seenRel := make(map[string]struct{})

	if isHybridMode && isSearch {
		if hybrid, done := mr.relationshipHybridLeg(ctx, query, mode, seenRel, evidence, appendEvidence); done {
			return hybrid
		}
	}

	scopeSQL, scopeArgs := scopeClause(ctx, "relationship_memory", "relationship_memory")
	var rows *sql.Rows
	var err error
	likeAttempted := false
	if query != "" && mode != RetrievalRecency {
		likeAttempted = true
		like := "%" + query + "%"
		rows, err = mr.store.QueryContext(ctx,
			`SELECT id, entity_id, entity_name, trust_score, interaction_summary, interaction_count, last_interaction,
			        julianday('now') - julianday(COALESCE(updated_at, created_at)) AS age_days
			 FROM relationship_memory
			 WHERE (entity_name LIKE ? OR interaction_summary LIKE ?)`+scopeSQL+`
			 ORDER BY interaction_count DESC, trust_score DESC, COALESCE(updated_at, created_at) DESC LIMIT ?`,
			withLimit(append([]any{like, like}, scopeArgs...), mr.config.Settings.CandidateLimit)...)
	} else {
		rows, err = mr.store.QueryContext(ctx,
			`SELECT id, entity_id, entity_name, trust_score, interaction_summary, interaction_count, last_interaction,
			        julianday('now') - julianday(COALESCE(updated_at, created_at)) AS age_days
			 FROM relationship_memory
			 WHERE 1=1`+scopeSQL+`
			 ORDER BY interaction_count DESC, COALESCE(updated_at, created_at) DESC LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.CandidateLimit)...)
	}
	if err != nil {
		if isHybridMode && isSearch {
			annotateRetrievalPath(ctx, RetrievalTierRelationship, RetrievalPathEmpty)
		}
		return evidence
	}

	var likeEmitted int
	evidence, likeEmitted = scanRelationshipRows(rows, mode, seenRel, evidence, appendEvidence)

	if query != "" && mode != RetrievalRecency && likeEmitted == 0 {
		// Final browse fallback when both hybrid and filtered-LIKE found
		// nothing for this entity. Mirrors the pre-M3.2 behaviour so we
		// never silently lose relationship context for searches that
		// don't lexically match.
		rows, err = mr.store.QueryContext(ctx,
			`SELECT id, entity_id, entity_name, trust_score, interaction_summary, interaction_count, last_interaction,
			        julianday('now') - julianday(COALESCE(updated_at, created_at)) AS age_days
			 FROM relationship_memory
			 WHERE 1=1`+scopeSQL+`
			 ORDER BY interaction_count DESC, COALESCE(updated_at, created_at) DESC LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.CandidateLimit)...)
		if err != nil {
			if isHybridMode && isSearch {
				annotateRetrievalPath(ctx, RetrievalTierRelationship, RetrievalPathEmpty)
			}
			return evidence
		}
		evidence, _ = scanRelationshipRows(rows, mode, seenRel, evidence, appendEvidence)
	}

	if isHybridMode && isSearch {
		switch {
		case likeAttempted && likeEmitted > 0:
			annotateRetrievalPath(ctx, RetrievalTierRelationship, RetrievalPathLikeFallback)
		default:
			annotateRetrievalPath(ctx, RetrievalTierRelationship, RetrievalPathEmpty)
		}
	}
	return evidence
}

// relationshipHybridLeg runs the BM25+vector hybrid search for the
// relationship tier. It returns the collected evidence and done=true when the
// leg produced rows (the caller should return immediately); done=false signals
// the caller to fall through to the LIKE safety net. It records seen ids and
// annotates the retrieval path when it produces evidence.
func (mr *Retriever) relationshipHybridLeg(ctx context.Context, query string, mode RetrievalMode, seenRel map[string]struct{}, evidence []Evidence, appendEvidence func([]Evidence, Evidence) []Evidence) ([]Evidence, bool) {
	weight := mr.config.HybridWeight
	if weight <= 0 {
		weight = AdaptiveHybridWeight(mr.estimateCorpusSize(ctx))
	}
	results := mr.hybridSearch(ctx, query, db.SearchPool{Layer: "relationship_memory"}, mr.config.Settings.FilteredSearchRows, weight)
	hybridEmitted := 0
	var hybridFTS int
	for _, hr := range results {
		if hr.SourceTable != "relationship_memory" {
			continue
		}
		var (
			id, entityID, entityName string
			trustScore               float64
			interactionSummary       sql.NullString
			interactionCount         int
			lastInteraction          sql.NullString
			ageDays                  float64
		)
		relScopeSQL, relScopeArgs := scopeClause(ctx, "relationship_memory", "relationship_memory")
		err := mr.store.QueryRowContext(ctx,
			`SELECT id, entity_id, entity_name, trust_score, interaction_summary,
			        interaction_count, last_interaction,
			        julianday('now') - julianday(COALESCE(updated_at, created_at))
			   FROM relationship_memory
			  WHERE id = ?`+relScopeSQL,
			append([]any{hr.SourceID}, relScopeArgs...)...,
		).Scan(&id, &entityID, &entityName, &trustScore, &interactionSummary,
			&interactionCount, &lastInteraction, &ageDays)
		if err != nil {
			continue
		}
		seenRel[id] = struct{}{}
		if hr.FTSScore > 0 {
			hybridFTS++
		}
		line := relationshipLine(entityName, trustScore, interactionCount, interactionSummary.String, interactionSummary.Valid, lastInteraction.String, lastInteraction.Valid)
		before := len(evidence)
		evidence = appendEvidence(evidence, Evidence{
			Content:        line,
			SourceTier:     TierRelationship,
			SourceID:       id,
			SourceTable:    "relationship_memory",
			SourceLabel:    relationshipSourceLabel(entityName, entityID),
			SourceCategory: "relationship",
			Score:          trustScore,
			FTSScore:       hr.FTSScore,
			AgeDays:        ageDays,
			AuthorityScore: trustScore,
			RetrievalMode:  mode.String(),
		})
		if len(evidence) > before {
			hybridEmitted++
		}
	}
	if hybridEmitted > 0 {
		annotateRetrievalPath(ctx, RetrievalTierRelationship, classifyFTSPath(hybridFTS))
		return evidence, true
	}
	// Hybrid produced zero relationship rows — fall through to LIKE
	// safety net. Annotation deferred until we know whether LIKE
	// produced anything.
	return nil, false
}

// scanRelationshipRows scans LIKE/browse relationship rows, skipping ids
// already seen, and returns the appended evidence plus the count of rows that
// actually fit within budget.
func scanRelationshipRows(rows *sql.Rows, mode RetrievalMode, seenRel map[string]struct{}, evidence []Evidence, appendEvidence func([]Evidence, Evidence) []Evidence) ([]Evidence, int) {
	defer func() { _ = rows.Close() }()
	emitted := 0
	for rows.Next() {
		var id, entityID, entityName string
		var trustScore float64
		var interactionSummary sql.NullString
		var interactionCount int
		var lastInteraction *string
		var ageDays float64
		if rows.Scan(&id, &entityID, &entityName, &trustScore, &interactionSummary, &interactionCount, &lastInteraction, &ageDays) != nil {
			continue
		}
		if _, dup := seenRel[id]; dup {
			continue
		}
		line := relationshipLine(entityName, trustScore, interactionCount, interactionSummary.String, interactionSummary.Valid, ptrStr(lastInteraction), lastInteraction != nil)
		before := len(evidence)
		evidence = appendEvidence(evidence, Evidence{
			Content:        line,
			SourceTier:     TierRelationship,
			SourceID:       id,
			SourceTable:    "relationship_memory",
			SourceLabel:    relationshipSourceLabel(entityName, entityID),
			SourceCategory: "relationship",
			Score:          trustScore,
			AgeDays:        ageDays,
			AuthorityScore: trustScore,
			RetrievalMode:  mode.String(),
		})
		if len(evidence) > before {
			emitted++
		}
	}
	return evidence, emitted
}

// relationshipLine formats a single relationship evidence line, appending the
// interaction summary and last-interaction timestamp when present.
func relationshipLine(entityName string, trustScore float64, interactionCount int, summary string, summaryValid bool, last string, lastValid bool) string {
	line := fmt.Sprintf("%s: trust=%.1f, interactions=%d", entityName, trustScore, interactionCount)
	if summaryValid && summary != "" {
		line += ", relation=" + summary
	}
	if lastValid {
		line += ", last=" + last
	}
	return line
}

// ptrStr dereferences a *string, returning "" for nil.
func ptrStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
