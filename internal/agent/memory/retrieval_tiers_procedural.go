// Code organization: part of package memory, split from retrieval_tiers.go (~500-line cap).
package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

func (mr *Retriever) retrieveProceduralMemory(ctx context.Context, query string, mode RetrievalMode, budgetTokens int) string {
	var b strings.Builder

	filtered := query != "" && mode != RetrievalRecency
	isHybridMode := mode == RetrievalHybrid || mode == RetrievalSemantic || mode == RetrievalANN
	isSearch := query != ""

	// Part 0: Reusable workflows (rich records with steps + preconditions).
	// Use the hybrid-first variant so workflow retrieval rides FTS
	// instead of a single LIKE prefilter.
	weight := mr.config.HybridWeight
	if weight <= 0 {
		weight = AdaptiveHybridWeight(mr.estimateCorpusSize(ctx))
	}
	workflows, wfErr := (&Manager{store: mr.store}).findWorkflowsHybrid(
		ctx, workflowQueryHint(query, filtered), weight, 5)
	if wfErr == nil {
		for _, wf := range workflows {
			writeWorkflowSummary(&b, wf)
		}
	}

	mr.writeProceduralToolStats(ctx, &b, query, mode, weight, filtered, isHybridMode, isSearch)
	mr.writeProceduralNamedSteps(ctx, &b, query, filtered)
	mr.writeProceduralLearnedSkills(ctx, &b, query, filtered)
	mr.writeProceduralOutcomePatterns(ctx, &b, query, filtered)

	return b.String()
}

// writeProceduralToolStats emits tool success/failure summaries (Part 1):
// hybrid FTS+vector primary path, then a LIKE safety net on the question's content words. It
// annotates the procedural retrieval path.
func (mr *Retriever) writeProceduralToolStats(ctx context.Context, b *strings.Builder, query string, mode RetrievalMode, weight float64, filtered, isHybridMode, isSearch bool) {
	scopeSQL, scopeArgs := scopeClause(ctx, "procedural_memory", "procedural_memory")
	hybridEmitted, hybridFTS := 0, 0
	if isHybridMode && isSearch {
		hybridEmitted, hybridFTS = mr.writeProceduralHybridStats(ctx, b, query, weight, scopeSQL, scopeArgs)
	}

	likeEmitted, likeAttempted := 0, false
	if hybridEmitted == 0 {
		likeEmitted, likeAttempted = mr.writeProceduralLikeStats(ctx, b, query, filtered, scopeSQL, scopeArgs)
	}

	if isHybridMode && isSearch {
		switch {
		case hybridEmitted > 0:
			annotateRetrievalPath(ctx, RetrievalTierProcedural, classifyFTSPath(hybridFTS))
		case likeAttempted && likeEmitted > 0:
			annotateRetrievalPath(ctx, RetrievalTierProcedural, RetrievalPathLikeFallback)
		default:
			annotateRetrievalPath(ctx, RetrievalTierProcedural, RetrievalPathEmpty)
		}
	}
}

func (mr *Retriever) writeProceduralHybridStats(ctx context.Context, b *strings.Builder, query string, weight float64, scopeSQL string, scopeArgs []any) (emitted, ftsHits int) {
	results := mr.searchTier(ctx, query, "procedural_memory", mr.config.Settings.FilteredSearchRows, weight)
	for _, hr := range results {
		if hr.SourceTable != "procedural_memory" {
			continue
		}
		var (
			name         string
			category     sql.NullString
			successCount int
			failureCount int
		)
		err := mr.store.QueryRowContext(ctx,
			`SELECT name, category, success_count, failure_count
			   FROM procedural_memory
			  WHERE id = ? AND (category IS NULL OR category != 'workflow')`+scopeSQL,
			append([]any{hr.SourceID}, scopeArgs...)...,
		).Scan(&name, &category, &successCount, &failureCount)
		if err != nil {
			continue
		}
		if writeToolStatLine(b, name, successCount, failureCount) {
			emitted++
			if hr.FTSScore > 0 {
				ftsHits++
			}
		}
	}
	return emitted, ftsHits
}

func (mr *Retriever) writeProceduralLikeStats(ctx context.Context, b *strings.Builder, query string, filtered bool, scopeSQL string, scopeArgs []any) (emitted int, attempted bool) {
	match, matchArgs := likeAnyTerm(db.ContentTerms(query), "name", "steps", "preconditions", "error_modes")
	if filtered && match == "" {
		return 0, false
	}
	var rows *sql.Rows
	var err error
	if filtered {
		attempted = true
		rows, err = mr.store.QueryContext(ctx,
			`SELECT name, success_count, failure_count FROM procedural_memory
			 WHERE (category IS NULL OR category != 'workflow')
			   AND `+match+scopeSQL+`
			 ORDER BY (success_count + failure_count) DESC LIMIT ?`,
			withLimit(append(matchArgs, scopeArgs...), mr.config.Settings.ProceduralStatRows)...)
	} else {
		rows, err = mr.store.QueryContext(ctx,
			`SELECT name, success_count, failure_count FROM procedural_memory
			 WHERE (category IS NULL OR category != 'workflow')`+scopeSQL+`
			 ORDER BY (success_count + failure_count) DESC LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.ProceduralStatRows)...)
	}
	if err != nil {
		return 0, attempted
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		var successCount, failureCount int
		if rows.Scan(&name, &successCount, &failureCount) != nil {
			continue
		}
		if writeToolStatLine(b, name, successCount, failureCount) {
			emitted++
		}
	}
	return emitted, attempted
}

func writeToolStatLine(b *strings.Builder, name string, successCount, failureCount int) bool {
	total := successCount + failureCount
	if total == 0 {
		return false
	}
	pct := float64(successCount) / float64(total) * 100
	fmt.Fprintf(b, "- %s: %d/%d (%.0f%% success)\n", name, successCount, total, pct)
	return true
}

// writeProceduralNamedSteps emits active procedural_memory rows that hold explicit steps
// (such as seed pack procedures) matching a content word of the question. There is no browse
// fallback: unrelated questions receive no procedure rows (F7).
func (mr *Retriever) writeProceduralNamedSteps(ctx context.Context, b *strings.Builder, query string, filtered bool) {
	if !filtered {
		return
	}
	match, matchArgs := likeAnyTerm(db.ContentTerms(query), "name", "steps")
	if match == "" {
		return
	}
	scopeSQL, scopeArgs := scopeClause(ctx, "procedural_memory", "procedural_memory")
	procs, err := db.NewSeedPackRepository(mr.store).FindNamedProcedureSteps(ctx, match, matchArgs, scopeSQL, scopeArgs, mr.config.Settings.ProceduralItemRows)
	if err != nil {
		return
	}
	for _, p := range procs {
		fmt.Fprintf(b, "- [procedure] %s: %s\n", p.Name, strings.Join(strings.Fields(p.Steps), " "))
	}
}

// writeProceduralLearnedSkills emits auto-detected learned procedures (Part 2) that match a content
// word of the question. There is no browse fallback: a question about something else gets none.
func (mr *Retriever) writeProceduralLearnedSkills(ctx context.Context, b *strings.Builder, query string, filtered bool) {
	// learned_skills is not a scoped memory layer, so no row can satisfy a scope filter: under a
	// filter the whole section is dropped (fail closed) rather than returned unfiltered.
	if len(ScopeFiltersFrom(ctx)) > 0 {
		return
	}
	var skillRows *sql.Rows
	var err error
	if filtered {
		match, matchArgs := likeAnyTerm(db.ContentTerms(query), "name", "description", "steps_json")
		if match == "" {
			return
		}
		skillRows, err = mr.store.QueryContext(ctx,
			`SELECT name, success_count, priority FROM learned_skills
			 WHERE memory_state = 'active' AND success_count >= ?
			   AND `+match+`
			 ORDER BY priority DESC, success_count DESC LIMIT ?`,
			append(append([]any{mr.config.Settings.SkillMinSuccesses}, matchArgs...), mr.config.Settings.ProceduralItemRows)...)
	} else {
		skillRows, err = mr.store.QueryContext(ctx,
			`SELECT name, success_count, priority FROM learned_skills
			 WHERE memory_state = 'active' AND success_count >= ?
			 ORDER BY priority DESC, success_count DESC LIMIT ?`, mr.config.Settings.SkillMinSuccesses, mr.config.Settings.ProceduralItemRows)
	}
	if err == nil {
		for skillRows.Next() {
			var name string
			var successCount, priority int
			if skillRows.Scan(&name, &successCount, &priority) != nil {
				continue
			}
			fmt.Fprintf(b, "- [learned] %s: %d runs, priority=%d\n", name, successCount, priority)
		}
		_ = skillRows.Close()
	}
}

// writeProceduralOutcomePatterns emits reusable procedural outcome patterns
// (Part 3) promoted from structured episode summaries — prior successes,
// failures, and mixed outcomes — with an FTS primary path and LIKE fallback.
func (mr *Retriever) writeProceduralOutcomePatterns(ctx context.Context, b *strings.Builder, query string, filtered bool) {
	ftsScopeSQL, ftsScopeArgs := scopeClause(ctx, "semantic_memory", "sm")
	scopeSQL, scopeArgs := scopeClause(ctx, "semantic_memory", "semantic_memory")

	outcomeRows, err := mr.queryProceduralOutcomes(ctx, query, filtered, ftsScopeSQL, ftsScopeArgs, scopeSQL, scopeArgs)
	if err != nil || outcomeRows == nil {
		return
	}
	emitted := writeProceduralOutcomeRows(b, outcomeRows)
	if !filtered || emitted > 0 {
		return
	}
	like := "%" + query + "%"
	fallbackRows, ferr := mr.store.QueryContext(ctx,
		`SELECT value, confidence
		   FROM semantic_memory
		  WHERE category = 'procedural_outcome'
		    AND memory_state = 'active'
		    AND value LIKE ?`+scopeSQL+`
		  ORDER BY confidence DESC, updated_at DESC
		  LIMIT ?`,
		withLimit(append([]any{like}, scopeArgs...), mr.config.Settings.ProceduralItemRows)...,
	)
	if ferr == nil {
		writeProceduralOutcomeRows(b, fallbackRows)
	}
}

func (mr *Retriever) queryProceduralOutcomes(ctx context.Context, query string, filtered bool, ftsScopeSQL string, ftsScopeArgs []any, scopeSQL string, scopeArgs []any) (*sql.Rows, error) {
	if !filtered {
		return mr.store.QueryContext(ctx,
			`SELECT value, confidence
			   FROM semantic_memory
			  WHERE category = 'procedural_outcome'
			    AND memory_state = 'active'`+scopeSQL+`
			  ORDER BY confidence DESC, updated_at DESC
			  LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.ProceduralItemRows)...)
	}
	ftsQuery := mr.ftsQuery(ctx, query)
	if ftsQuery == "" {
		return nil, nil
	}
	return mr.store.QueryContext(ctx,
		`SELECT sm.value, sm.confidence
		   FROM memory_fts fts
		   JOIN semantic_memory sm ON sm.id = fts.source_id
		  WHERE fts.source_table = 'semantic_memory'
		    AND memory_fts MATCH ?
		    AND sm.category = 'procedural_outcome'
		    AND sm.memory_state = 'active'`+ftsScopeSQL+`
		  ORDER BY bm25(memory_fts), sm.confidence DESC, sm.updated_at DESC
		  LIMIT ?`,
		withLimit(append([]any{ftsQuery}, ftsScopeArgs...), mr.config.Settings.ProceduralItemRows)...,
	)
}

func writeProceduralOutcomeRows(b *strings.Builder, rows *sql.Rows) int {
	defer func() { _ = rows.Close() }()
	emitted := 0
	for rows.Next() {
		var value string
		var confidence float64
		if rows.Scan(&value, &confidence) != nil || strings.TrimSpace(value) == "" {
			continue
		}
		fmt.Fprintf(b, "- [outcome %.2f] %s\n", confidence, value)
		emitted++
	}
	return emitted
}

// retrieveRelationshipMemory formats relationship data.

// likeAnyTerm builds a SQL condition that holds when any of the columns contains any of the terms,
// and its arguments. It returns "" when there are no terms, so the caller matches nothing rather
// than everything. LIKE wildcards in a term are escaped: "read_file" matches only itself.
func likeAnyTerm(terms []string, columns ...string) (string, []any) {
	if len(terms) == 0 || len(columns) == 0 {
		return "", nil
	}
	escape := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
	var parts []string
	var args []any
	for _, t := range terms {
		pattern := "%" + escape.Replace(t) + "%"
		for _, c := range columns {
			parts = append(parts, c+` LIKE ? ESCAPE '\'`)
			args = append(args, pattern)
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}
