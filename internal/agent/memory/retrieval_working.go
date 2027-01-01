// Code organization: part of package memory, split from retrieval.go (~500-line cap).
package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

func (mr *Retriever) retrievePlannedEvidence(ctx context.Context, subgoals []Subgoal, router *Router, intents []IntentSignal, totalTokens int, queryEmbed []float32, corpusSize int) []Evidence {
	var jobs []tierRetrievalJob
	for subgoalIndex, sg := range subgoals {
		plan := router.PlanWithContext(ctx, sg.Question, intents)
		for targetIndex, target := range plan.Targets {
			tierBudget := int(float64(totalTokens) * target.Budget)
			if tierBudget <= 0 {
				continue
			}
			jobs = append(jobs, tierRetrievalJob{
				SubgoalIndex: subgoalIndex,
				TargetIndex:  targetIndex,
				Question:     sg.Question,
				Target:       target,
				BudgetTokens: tierBudget / mr.charsPerToken,
			})
		}
	}
	if tracer := retrievalTracerFromContext(ctx); tracer != nil {
		tracer.Annotate("retrieval.parallel.enabled", true)
		tracer.Annotate("retrieval.parallel.subgoals", len(subgoals))
		tracer.Annotate("retrieval.parallel.targets", len(jobs))
	}
	results := runTierRetrievalJobs(ctx, jobs, func(ctx context.Context, job tierRetrievalJob) []Evidence {
		return mr.retrieveTier(ctx, job.Target.Tier, job.Target.Mode, job.Question, queryEmbed, job.BudgetTokens, corpusSize)
	})
	var allEvidence []Evidence
	for _, result := range results {
		for i, ev := range result.Evidence {
			positionDecay := 1.0 - (float64(i) * 0.02)
			if positionDecay < 0.1 {
				positionDecay = 0.1
			}
			ev.RouteWeight = result.Target.Weight
			ev.PositionDecay = positionDecay
			ev.SourceTier = result.Target.Tier
			if ev.RetrievalMode == "" {
				ev.RetrievalMode = result.Target.Mode.String()
			}
			allEvidence = append(allEvidence, ev)
		}
	}
	return allEvidence
}

// isBenchmarkChannel reports whether ctx belongs to a benchmark exercise turn (#325).
func isBenchmarkChannel(ctx context.Context) bool {
	return strings.EqualFold(strings.TrimSpace(core.ChannelLabelFromCtx(ctx)), "benchmark")
}

// filterBenchmarkOriginEvidence drops memories originating from other benchmark
// sessions when the current turn is itself a benchmark turn, matching
// recall_memory's #235 isolation rule (#325).
func filterBenchmarkOriginEvidence(ctx context.Context, store *db.Store, curSessionID string, items []Evidence) []Evidence {
	if !isBenchmarkChannel(ctx) || store == nil || len(items) == 0 {
		return items
	}
	byTable := make(map[string][]string)
	seenByTable := make(map[string]map[string]struct{})
	for _, ev := range items {
		table, id := evidenceOriginRef(ev)
		if table == "" || id == "" {
			continue
		}
		if seenByTable[table] == nil {
			seenByTable[table] = make(map[string]struct{})
		}
		if _, dup := seenByTable[table][id]; !dup {
			seenByTable[table][id] = struct{}{}
			byTable[table] = append(byTable[table], id)
		}
	}
	originsByTable := make(map[string]map[string]db.MemoryOriginRow, len(byTable))
	for table, ids := range byTable {
		originsByTable[table] = db.LookupMemoryOrigins(ctx, store, table, ids)
	}
	cur := strings.TrimSpace(curSessionID)
	if cur == "" {
		cur = strings.TrimSpace(core.SessionIDFromCtx(ctx))
	}
	out := make([]Evidence, 0, len(items))
	for _, ev := range items {
		table, id := evidenceOriginRef(ev)
		if orig, ok := originsByTable[table][id]; ok {
			if db.IsBenchmarkScopeKey(orig.ScopeKey) && (cur == "" || orig.SessionID != cur) {
				continue
			}
		}
		out = append(out, ev)
	}
	return out
}

func evidenceOriginRef(ev Evidence) (table, id string) {
	id = ev.SourceID
	if id == "" {
		id = ev.scopeRowID
	}
	table = ev.SourceTable
	if table == "" {
		table = ev.scopeLayer
	}
	if table == "" {
		table = evidenceSourceTable(ev)
	}
	return table, id
}

func evidenceSourceTable(ev Evidence) string {
	if ev.SourceTable != "" {
		return ev.SourceTable
	}
	switch ev.SourceTier {
	case TierEpisodic:
		return "episodic_memory"
	case TierSemantic:
		return "semantic_memory"
	case TierProcedural:
		return "procedural_memory"
	case TierRelationship:
		return "relationship_memory"
	default:
		return ""
	}
}

// retrieveAmbientRecent fetches episodic memories from the last N hours,
// regardless of query match. This ensures the agent knows about recent actions
// even on unrelated queries (Rust: recent ambient context injection).
func (mr *Retriever) retrieveAmbientRecent(ctx context.Context, hours int) string {
	scopeSQL, scopeArgs := scopeClause(ctx, "episodic_memory", "episodic_memory")
	rows, err := mr.store.QueryContext(ctx,
		`SELECT id, classification, content, created_at FROM episodic_memory
		 WHERE memory_state = 'active'
		 AND created_at >= datetime('now', ?)`+scopeSQL+`
		 ORDER BY created_at DESC LIMIT ?`,
		withLimit(append([]any{fmt.Sprintf("-%d hours", hours)}, scopeArgs...), mr.config.Settings.AmbientRows)...,
	)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()

	type ambientRow struct {
		id, classification, content, createdAt string
	}
	var collected []ambientRow
	var ids []string
	for rows.Next() {
		var r ambientRow
		if err := rows.Scan(&r.id, &r.classification, &r.content, &r.createdAt); err != nil {
			continue
		}
		collected = append(collected, r)
		ids = append(ids, r.id)
	}
	var origins map[string]db.MemoryOriginRow
	if isBenchmarkChannel(ctx) && len(ids) > 0 {
		origins = db.LookupMemoryOrigins(ctx, mr.store, "episodic_memory", ids)
	}
	cur := strings.TrimSpace(core.SessionIDFromCtx(ctx))
	var lines []string
	for _, r := range collected {
		if orig, ok := origins[r.id]; ok {
			if db.IsBenchmarkScopeKey(orig.ScopeKey) && (cur == "" || orig.SessionID != cur) {
				continue
			}
		}
		// Format: [HH:MM] (classification) content
		timeStr := r.createdAt
		if len(timeStr) > 16 {
			timeStr = timeStr[11:16] // Extract HH:MM
		}
		lines = append(lines, fmt.Sprintf("- [%s] (%s) %s", timeStr, r.classification, r.content))
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n")
}

type workingMemoryCandidate struct {
	entryType string
	content   string
	recency   int
	score     float64
}

// retrieveWorkingMemory fetches compact short-term state from the working_memory
// table. When a current query is available, selection is relevance-aware so
// older but directly related current-session facts are not crowded out by newer
// low-value summaries.
func (mr *Retriever) retrieveWorkingMemory(ctx context.Context, sessionID, query string, budgetTokens int) string {
	maxChars := budgetTokens * mr.charsPerToken
	scopeSQL, scopeArgs := scopeClause(ctx, "working_memory", "working_memory")
	rows, err := mr.store.QueryContext(ctx,
		`SELECT entry_type, content FROM working_memory
		 WHERE session_id = ?`+scopeSQL+` ORDER BY created_at DESC LIMIT ?`,
		withLimit(append([]any{sessionID}, scopeArgs...), mr.config.Settings.WorkingScanRows)...)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()

	queryTokens := workingMemoryTokens(query)
	var candidates []workingMemoryCandidate
	recency := 0
	for rows.Next() {
		var entryType, content string
		if rows.Scan(&entryType, &content) != nil {
			continue
		}
		recency++
		score := workingMemoryRelevanceScore(entryType, content, queryTokens, recency)
		candidates = append(candidates, workingMemoryCandidate{
			entryType: entryType,
			content:   content,
			recency:   recency,
			score:     score,
		})
	}
	if len(queryTokens) > 0 {
		sort.SliceStable(candidates, func(i, j int) bool {
			if candidates[i].score == candidates[j].score {
				return candidates[i].recency < candidates[j].recency
			}
			return candidates[i].score > candidates[j].score
		})
	}

	recall, used := assembleDedupedRecall(candidates, maxChars)
	var b strings.Builder
	b.WriteString(recall)

	// Cross-session continuity: if working memory is empty for this session,
	// inject the most recent session summary to provide context. updated_at has whole-second
	// resolution, so two summaries written in one second tie; rowid DESC makes the later write
	// win. Without it SQLite picked either, and the recall evaluation passed or failed by timing.
	if used == 0 && mr.store != nil {
		var summary string
		sumScopeSQL, sumScopeArgs := scopeClause(ctx, "semantic_memory", "semantic_memory")
		err := mr.store.QueryRowContext(ctx,
			`SELECT value FROM semantic_memory
			 WHERE category = 'session_summary' AND memory_state = 'active'`+sumScopeSQL+`
			 ORDER BY updated_at DESC, rowid DESC LIMIT 1`, sumScopeArgs...).Scan(&summary)
		if err == nil && summary != "" {
			b.WriteString("- Previously: ")
			b.WriteString(summary)
			b.WriteString("\n")
		}
	}

	return b.String()
}

// assembleDedupedRecall renders the working-memory candidates into the recall block,
// skipping any whose content DUPLICATES one already surfaced this turn. Repetitive
// self-status/greetings pile up as many near-identical working_memory rows; surfacing
// all of them feeds a self-reinforcing loop — the model reproduces the phrase verbatim,
// the reproduction is stored again, and recall re-surfaces it next turn (recorded:
// byte-identical greetings across ~11 turns, "please shut up"). Deduping the RECALL
// breaks the amplification WITHOUT dropping any stored memory. Returns the rendered
// block and the byte count used (0 => the caller falls back to a session summary).
func assembleDedupedRecall(candidates []workingMemoryCandidate, maxChars int) (string, int) {
	var b strings.Builder
	used := 0
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		key := normalizeRecallContent(candidate.content)
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue // an identical memory is already in this turn's recall
		}
		if used+len(candidate.content) > maxChars {
			break
		}
		seen[key] = struct{}{}
		b.WriteString("- ")
		b.WriteString(candidate.content)
		b.WriteString("\n")
		used += len(candidate.content)
	}
	return b.String(), used
}

// normalizeRecallContent collapses whitespace and case so byte-identical and
// trivially-varied duplicates share a dedup key. Conservative on purpose: it only
// coalesces genuine duplicates, never distinct-but-similar memories (no fuzzy/semantic
// threshold that could silently drop real recall).
func normalizeRecallContent(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func workingMemoryRelevanceScore(entryType, content string, queryTokens map[string]struct{}, recency int) float64 {
	if len(queryTokens) == 0 {
		return 0
	}
	contentTokens := workingMemoryTokens(content)
	if len(contentTokens) == 0 {
		return 0
	}
	matches := 0
	for tok := range queryTokens {
		if _, ok := contentTokens[tok]; ok {
			matches++
		}
	}
	score := float64(matches)
	switch entryType {
	case "plan", "assumption":
		score += 0.35
	case "turn_summary":
		score += 0.15
	}
	if recency <= 5 {
		score += 0.25
	} else if recency <= 15 {
		score += 0.1
	}
	return score
}

func workingMemoryTokens(text string) map[string]struct{} {
	stop := map[string]struct{}{
		"about": {}, "after": {}, "again": {}, "also": {}, "because": {},
		"from": {}, "have": {}, "into": {}, "only": {}, "should": {},
		"that": {}, "this": {}, "what": {}, "when": {}, "where": {},
		"which": {}, "with": {}, "would": {}, "your": {},
	}
	tokens := make(map[string]struct{})
	for _, tok := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		if len(tok) < 4 {
			continue
		}
		if _, skip := stop[tok]; skip {
			continue
		}
		tokens[tok] = struct{}{}
	}
	return tokens
}

// retrieveTier dispatches a query to a specific memory tier and returns content strings.
func (mr *Retriever) retrieveTier(ctx context.Context, tier MemoryTier, mode RetrievalMode, query string, queryEmbed []float32, budgetTokens int, corpusSize int) []Evidence {
	switch tier {
	case TierEpisodic:
		raw, ids := mr.retrieveEpisodicRefs(ctx, query, queryEmbed, budgetTokens, corpusSize)
		return wrapTierEntriesWithRefs(tier, mode, raw, "episodic_memory", ids)
	case TierSemantic:
		return mr.retrieveSemanticEvidence(ctx, query, mode, budgetTokens)
	case TierProcedural:
		return wrapTierEntries(tier, mode, mr.retrieveProceduralMemory(ctx, query, mode, budgetTokens))
	case TierRelationship:
		return mr.retrieveRelationshipEvidence(ctx, query, mode, budgetTokens)
	default:
		return nil
	}
}

func wrapTierEntries(tier MemoryTier, mode RetrievalMode, raw string) []Evidence {
	if raw == "" {
		return nil
	}
	var entries []Evidence
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "- ") {
			continue
		}
		content := strings.TrimPrefix(line, "- ")
		score := 0.0
		if strings.HasPrefix(content, "(sim=") {
			if end := strings.Index(content, ") "); end > 5 {
				var parsed float64
				if _, err := fmt.Sscanf(content[5:end], "%f", &parsed); err == nil {
					score = parsed
					content = content[end+2:]
				}
			}
		}
		entries = append(entries, Evidence{
			Content:       content,
			SourceTier:    tier,
			Score:         score,
			RetrievalMode: mode.String(),
		})
	}
	return entries
}

// countByTier counts evidence entries from a specific tier.
func countByTier(evidence []Evidence, tier MemoryTier) int {
	n := 0
	for _, e := range evidence {
		if e.SourceTier == tier {
			n++
		}
	}
	return n
}

// estimateCorpusSize returns the approximate number of memory entries across tiers.
func (mr *Retriever) estimateCorpusSize(ctx context.Context) int {
	if mr.store == nil {
		return 0
	}
	var count int
	_ = mr.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_index WHERE confidence > 0.1`).Scan(&count)
	return count
}
