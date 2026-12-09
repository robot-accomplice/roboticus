// Code organization: part of package memory, split from retrieval_tiers.go (~500-line cap).
package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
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

	mr.writeProceduralToolStats(ctx, &b, query, mode, weight, filtered, isHybridMode, isSearch, len(workflows))
	mr.writeProceduralLearnedSkills(ctx, &b, query, filtered)
	mr.writeProceduralOutcomePatterns(ctx, &b, query, filtered)

	return b.String()
}

// writeProceduralToolStats emits tool success/failure summaries (Part 1):
// hybrid FTS+vector primary path, LIKE safety net, and a final browse fallback
// when the workflow tier was also empty. It annotates the procedural retrieval
// path. workflowCount is len(workflows) from Part 0, used to gate the browse
// fallback.
func (mr *Retriever) writeProceduralToolStats(ctx context.Context, b *strings.Builder, query string, mode RetrievalMode, weight float64, filtered, isHybridMode, isSearch bool, workflowCount int) {
	scopeSQL, scopeArgs := scopeClause(ctx, "procedural_memory", "procedural_memory")
	hybridEmitted := 0
	var hybridFTS int
	if isHybridMode && isSearch {
		results := mr.hybridSearch(ctx, query, mr.config.Settings.FilteredSearchRows, weight)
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
			total := successCount + failureCount
			if total == 0 {
				continue
			}
			pct := float64(successCount) / float64(total) * 100
			fmt.Fprintf(b, "- %s: %d/%d (%.0f%% success)\n", name, successCount, total, pct)
			hybridEmitted++
			if hr.FTSScore > 0 {
				hybridFTS++
			}
		}
	}

	var rows *sql.Rows
	var err error
	likeEmitted := 0
	likeAttempted := false
	if hybridEmitted == 0 {
		// Hybrid leg returned zero relevant procedural rows; engage the
		// LIKE safety net (or the no-search browse path).
		if filtered {
			likeAttempted = true
			like := "%" + query + "%"
			rows, err = mr.store.QueryContext(ctx,
				`SELECT name, success_count, failure_count FROM procedural_memory
				 WHERE (category IS NULL OR category != 'workflow')
				   AND (name LIKE ? OR steps LIKE ? OR preconditions LIKE ? OR error_modes LIKE ?)`+scopeSQL+`
				 ORDER BY (success_count + failure_count) DESC LIMIT ?`,
				withLimit(append([]any{like, like, like, like}, scopeArgs...), mr.config.Settings.ProceduralStatRows)...)
		} else {
			rows, err = mr.store.QueryContext(ctx,
				`SELECT name, success_count, failure_count FROM procedural_memory
				 WHERE (category IS NULL OR category != 'workflow')`+scopeSQL+`
				 ORDER BY (success_count + failure_count) DESC LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.ProceduralStatRows)...)
		}
		if err == nil {
			for rows.Next() {
				var name string
				var successCount, failureCount int
				if rows.Scan(&name, &successCount, &failureCount) != nil {
					continue
				}
				total := successCount + failureCount
				if total == 0 {
					continue
				}
				pct := float64(successCount) / float64(total) * 100
				fmt.Fprintf(b, "- %s: %d/%d (%.0f%% success)\n", name, successCount, total, pct)
				likeEmitted++
			}
			_ = rows.Close()
			if filtered && likeEmitted == 0 && workflowCount == 0 {
				// Final browse fallback when filtered LIKE matched nothing
				// and the workflow tier was empty too — keeps procedural
				// retrieval from silently disappearing.
				rows, err = mr.store.QueryContext(ctx,
					`SELECT name, success_count, failure_count FROM procedural_memory
					 WHERE (category IS NULL OR category != 'workflow')`+scopeSQL+`
					 ORDER BY (success_count + failure_count) DESC LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.ProceduralStatRows)...)
				if err == nil {
					for rows.Next() {
						var name string
						var successCount, failureCount int
						if rows.Scan(&name, &successCount, &failureCount) != nil {
							continue
						}
						total := successCount + failureCount
						if total == 0 {
							continue
						}
						pct := float64(successCount) / float64(total) * 100
						fmt.Fprintf(b, "- %s: %d/%d (%.0f%% success)\n", name, successCount, total, pct)
					}
					_ = rows.Close()
				}
			}
		}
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

// writeProceduralLearnedSkills emits auto-detected learned procedures (Part 2)
// with a filtered query and a browse fallback when the filter matched nothing.
func (mr *Retriever) writeProceduralLearnedSkills(ctx context.Context, b *strings.Builder, query string, filtered bool) {
	// learned_skills is not a scoped memory layer, so no row can satisfy a scope filter: under a
	// filter the whole section is dropped (fail closed) rather than returned unfiltered.
	if len(ScopeFiltersFrom(ctx)) > 0 {
		return
	}
	var skillRows *sql.Rows
	var err error
	if filtered {
		like := "%" + query + "%"
		skillRows, err = mr.store.QueryContext(ctx,
			`SELECT name, success_count, priority FROM learned_skills
			 WHERE memory_state = 'active' AND success_count >= ?
			   AND (name LIKE ? OR description LIKE ? OR steps_json LIKE ?)
			 ORDER BY priority DESC, success_count DESC LIMIT ?`,
			mr.config.Settings.SkillMinSuccesses, like, like, like, mr.config.Settings.ProceduralItemRows)
	} else {
		skillRows, err = mr.store.QueryContext(ctx,
			`SELECT name, success_count, priority FROM learned_skills
			 WHERE memory_state = 'active' AND success_count >= ?
			 ORDER BY priority DESC, success_count DESC LIMIT ?`, mr.config.Settings.SkillMinSuccesses, mr.config.Settings.ProceduralItemRows)
	}
	if err == nil {
		emitted := 0
		for skillRows.Next() {
			var name string
			var successCount, priority int
			if skillRows.Scan(&name, &successCount, &priority) != nil {
				continue
			}
			fmt.Fprintf(b, "- [learned] %s: %d runs, priority=%d\n", name, successCount, priority)
			emitted++
		}
		_ = skillRows.Close()
		if filtered && emitted == 0 {
			skillRows, err = mr.store.QueryContext(ctx,
				`SELECT name, success_count, priority FROM learned_skills
				 WHERE memory_state = 'active' AND success_count >= ?
				 ORDER BY priority DESC, success_count DESC LIMIT ?`, mr.config.Settings.SkillMinSuccesses, mr.config.Settings.ProceduralItemRows)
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
	}
}

// writeProceduralOutcomePatterns emits reusable procedural outcome patterns
// (Part 3) promoted from structured episode summaries — prior successes,
// failures, and mixed outcomes — with an FTS primary path and LIKE fallback.
func (mr *Retriever) writeProceduralOutcomePatterns(ctx context.Context, b *strings.Builder, query string, filtered bool) {
	var outcomeRows *sql.Rows
	var err error
	ftsScopeSQL, ftsScopeArgs := scopeClause(ctx, "semantic_memory", "sm")
	scopeSQL, scopeArgs := scopeClause(ctx, "semantic_memory", "semantic_memory")
	if filtered {
		ftsQuery := mr.ftsQuery(ctx, query)
		if ftsQuery != "" {
			outcomeRows, err = mr.store.QueryContext(ctx,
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
	} else {
		outcomeRows, err = mr.store.QueryContext(ctx,
			`SELECT value, confidence
			   FROM semantic_memory
			  WHERE category = 'procedural_outcome'
			    AND memory_state = 'active'`+scopeSQL+`
			  ORDER BY confidence DESC, updated_at DESC
			  LIMIT ?`, withLimit(scopeArgs, mr.config.Settings.ProceduralItemRows)...)
	}
	if err == nil && outcomeRows != nil {
		emitted := 0
		for outcomeRows.Next() {
			var value string
			var confidence float64
			if outcomeRows.Scan(&value, &confidence) != nil {
				continue
			}
			if strings.TrimSpace(value) == "" {
				continue
			}
			fmt.Fprintf(b, "- [outcome %.2f] %s\n", confidence, value)
			emitted++
		}
		_ = outcomeRows.Close()
		if filtered && emitted == 0 {
			like := "%" + query + "%"
			outcomeRows, err = mr.store.QueryContext(ctx,
				`SELECT value, confidence
				   FROM semantic_memory
				  WHERE category = 'procedural_outcome'
				    AND memory_state = 'active'
				    AND value LIKE ?`+scopeSQL+`
				  ORDER BY confidence DESC, updated_at DESC
				  LIMIT ?`,
				withLimit(append([]any{like}, scopeArgs...), mr.config.Settings.ProceduralItemRows)...,
			)
			if err == nil {
				for outcomeRows.Next() {
					var value string
					var confidence float64
					if outcomeRows.Scan(&value, &confidence) != nil {
						continue
					}
					if strings.TrimSpace(value) == "" {
						continue
					}
					fmt.Fprintf(b, "- [outcome %.2f] %s\n", confidence, value)
				}
				_ = outcomeRows.Close()
			}
		}
	}
}

// retrieveRelationshipMemory formats relationship data.
