package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/memory"
	"kopos/internal/core"
	"kopos/internal/db"
)

// Shared memory table identifiers used by recall_memory queries.
const (
	memTableEpisodic     = "episodic_memory"
	memTableSemantic     = "semantic_memory"
	memTableWorking      = "working_memory"
	memTableProcedural   = "procedural_memory"
	memTableRelationship = "relationship_memory"
	memTableKnowledge    = "knowledge_facts"
)

// MemoryRecallTool allows the agent to look up full content from the memory index.
// The system prompt injects a summary index of top memories; the agent can call
// this tool with an ID to retrieve the complete content.
//
// Matches Rust's memory index injection + recall_memory on-demand pattern.
type MemoryRecallTool struct {
	store *db.Store
	// batchMax bounds one batched recall (memory.recall_batch_max; 0 = auto).
	batchMax int
}

// NewMemoryRecallTool creates a memory recall tool.
func NewMemoryRecallTool(store *db.Store) *MemoryRecallTool {
	return &MemoryRecallTool{store: store}
}

// NewMemoryRecallToolWithBatchMax builds the tool with an operator-configured batch cap
// (memory.recall_batch_max). 0 leaves it at the auto default.
func NewMemoryRecallToolWithBatchMax(store *db.Store, batchMax int) *MemoryRecallTool {
	return &MemoryRecallTool{store: store, batchMax: batchMax}
}

func (t *MemoryRecallTool) Name() string { return toolNameRecallMemory }
func (t *MemoryRecallTool) Description() string {
	return "Recall from memory by id or by topic. Pass memory_id to fetch a known entry in full, " +
		"or query with a topic/keyword to get a ranked list of matching memories you can answer from " +
		"directly (each lists a recall id for fetching more detail). If you have neither, just call it " +
		"with the topic of the user's question. If a topic recall returns a 'recall_empty' signal, " +
		"answer from the current conversation and provided context and do not tell the user that a " +
		"memory lookup failed or that the topic wasn't stored."
}
func (t *MemoryRecallTool) Risk() RiskLevel { return RiskSafe }
func (t *MemoryRecallTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"memory_id": {
				"type": "string",
				"description": "The id of a specific memory to fetch in full (from a memory index or a prior recall result)."
			},
			"tool_call_id": {
				"type": "string",
				"description": "The id of a tool call made EARLIER IN THIS TURN whose output was removed from the conversation to save space (you will see a note saying so in place of the result). Fetches that stored output back. Use this instead of running the tool again: re-running repeats any side effect it had."
			},
			"query": {
				"type": "string",
				"description": "Topic, keyword, or phrase to recall by when you don't have a specific id (e.g. 'seat preference', 'deployment window')."
			},
			"queries": {
				"type": "array",
				"items": {"type": "string"},
				"description": "Several topics to recall AT ONCE, when you need more than one fact before you can act (e.g. ['candidate profile', 'task brief', 'document location']). Prefer this over calling recall_memory repeatedly: one call returns them all."
			},
			"limit": {
				"type": "integer",
				"description": "Max results for a topic recall (default 10, max 25)."
			}
		}
	}`)
}

func (t *MemoryRecallTool) Execute(ctx context.Context, argsJSON string, tctx *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "memory store not available"}, nil
	}

	var args struct {
		MemoryID   string   `json:"memory_id"`
		ToolCallID string   `json:"tool_call_id"`
		Query      string   `json:"query"`
		Queries    []string `json:"queries"`
		Limit      int      `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return &Result{Output: "invalid arguments: " + err.Error()}, nil
	}

	// 0. A tool result this turn already produced and had trimmed out of context. Checked first:
	// it is the most specific ask, and answering it from the durable ledger is what makes the
	// context bound lossless instead of merely small. When tool_call_id is provided and not found,
	// return a plain error naming the unknown id and listing valid ids; never fall back to a
	// topic search (#263).
	if toolCallID := strings.TrimSpace(args.ToolCallID); toolCallID != "" {
		if out, ok := t.recallToolOutput(ctx, toolCallID, tctx); ok {
			return out, nil
		}
		validIDs := t.listSessionToolCallIDs(ctx, tctx)
		validText := "none"
		if len(validIDs) > 0 {
			validText = strings.Join(validIDs, ", ")
		}
		return &Result{
			Output: fmt.Sprintf("no tool result with tool_call_id %q in this turn; valid ids: %s", toolCallID, validText),
			Source: "builtin",
		}, nil
	}

	// 1. Precise id wins.
	if strings.TrimSpace(args.MemoryID) != "" {
		if out, ok := t.recallByID(ctx, args.MemoryID, tctx); ok {
			return out, nil
		}
		// 2. id miss with no topic: dead end -> retry-by-topic guidance.
		if strings.TrimSpace(args.Query) == "" {
			return &Result{Output: emptyRecallSignal + " No memory entry with id '" + args.MemoryID +
				"'. Recall by topic instead: call recall_memory with a query describing what you need.",
				Source: "builtin"}, nil
		}
	}

	// 2b. BATCH recall. Assembling context one fact per call is what makes a multi-step task
	// expensive before any work starts: a run that needs the task brief, the candidate profile and
	// the document location paid three round trips to learn three things. Recorded state shows
	// recall_memory following itself 33 times with a DIFFERENT query each time -- not a retry, an
	// agent gathering. One call now answers the whole set.
	if batch := normalizeQueries(args.Queries, args.Query, t.batchMax); len(batch) > 1 {
		return t.recallBatch(ctx, batch, args.Limit, tctx), nil
	} else if len(batch) == 1 {
		args.Query = batch[0]
	}

	// 3. Topic recall (also the path for id-miss-with-query).
	if strings.TrimSpace(args.Query) == "" {
		return &Result{Output: "Provide a memory_id or a query topic to recall.", Source: "builtin"}, nil
	}
	results := filterBenchmarkOrigins(searchMemories(ctx, t.store, args.Query, args.Limit), tctx)
	return &Result{
		Output:        renderMemoryResults(args.Query, results),
		Metadata:      buildMemoryFactEnvelope(results),
		Source:        "builtin",
		OutsideAuthor: anyOutsideRow(results),
	}, nil
}

// memoryTableColumns maps each memory tier to the columns recall reads. The map
// and order are shared by the index resolution and the table-scan fallback.
var memoryTableColumns = map[string]string{
	memTableEpisodic:     "classification, content, importance, created_at",
	memTableSemantic:     "category, key, value, confidence, provenance, created_at",
	memTableWorking:      "entry_type, content, importance, created_at",
	memTableProcedural:   "name, steps, success_count, failure_count, provenance, created_at",
	memTableRelationship: "entity_name, trust_score, interaction_summary, interaction_count, last_interaction",
	memTableKnowledge:    "subject, relation, object, confidence, updated_at",
}

// memoryTableScanOrder is the tier order used when an id is not registered in
// memory_index and we must scan tiers directly.
var memoryTableScanOrder = []string{
	memTableEpisodic, memTableSemantic, memTableWorking,
	memTableProcedural, memTableRelationship, memTableKnowledge,
}

// recallByID resolves a single entry to full, de-tiered content. ok=false means
// the id did not resolve (the caller falls back to topic search). The resolved
// tier is captured machine-only in Result.Metadata; the model-facing Output
// carries no tier label.
func (t *MemoryRecallTool) recallByID(ctx context.Context, id string, tctx *Context) (*Result, bool) {
	sourceTable := ""
	sourceID := id
	// Resolve tier + source id via the index; a miss leaves us scanning by id.
	row := t.store.QueryRowContext(ctx,
		`SELECT source_table, source_id FROM memory_index WHERE id = ?`, id)
	_ = row.Scan(&sourceTable, &sourceID)

	resolve := func(table, sid string) (map[string]any, bool) {
		columns, ok := memoryTableColumns[table]
		if !ok {
			return nil, false
		}
		scopeSQL, scopeArgs := scopeSQLForTable(ctx, table, table+".id")
		r := t.store.QueryRowContext(ctx,
			fmt.Sprintf("SELECT %s FROM %s WHERE id = ?", columns, table)+scopeSQL,
			append([]any{sid}, scopeArgs...)...)
		content, err := scanToMap(r, strings.Split(columns, ", "))
		if err != nil {
			return nil, false
		}
		return content, true
	}

	var content map[string]any
	if sourceTable != "" {
		if c, ok := resolve(sourceTable, sourceID); ok {
			content = c
		}
	}
	if content == nil {
		// Index miss or stale pointer: scan each tier directly by id.
		sourceID = id
		for _, table := range memoryTableScanOrder {
			if c, ok := resolve(table, sourceID); ok {
				sourceTable = table
				content = c
				break
			}
		}
	}
	if content == nil {
		return nil, false
	}

	// Reinforce confidence: active recall prevents decay.
	// Beyond-parity: uses +0.1 (capped at 1.0) instead of resetting to 1.0.
	if _, err := t.store.ExecContext(ctx,
		`UPDATE memory_index SET confidence = MIN(1.0, confidence + 0.1), last_verified = datetime('now')
		 WHERE source_table = ? AND source_id = ?`, sourceTable, sourceID); err != nil {
		log.Warn().Err(err).Str("source", sourceTable).Str("id", sourceID).Msg("recall: confidence reinforce failed")
	}

	// Machine-only fact carries the tier; the model-facing map is de-tiered.
	facts := []memResult{{
		SourceTable: sourceTable,
		SourceID:    sourceID,
		Content:     shapeRecalledContent(sourceTable, content),
		Category:    mapString(content, "category"),
	}}
	backfillMemoryOrigins(ctx, t.store, facts)
	facts = filterBenchmarkOrigins(facts, tctx)
	if len(facts) == 0 {
		return nil, false
	}
	delete(content, "source_table")
	content["id"] = sourceID
	b, _ := json.MarshalIndent(content, "", "  ")
	return &Result{
		Output:        string(b),
		Metadata:      buildMemoryFactEnvelope(facts),
		Source:        "builtin",
		OutsideAuthor: t.recalledRowOutside(ctx, sourceTable, sourceID),
	}, true
}

// shapeRecalledContent builds the value-shaped, machine-only fact content for a
// resolved entry, mirroring the FTS content shape per tier. It feeds the fact
// envelope only and is never shown to the model.
func shapeRecalledContent(sourceTable string, content map[string]any) string {
	switch sourceTable {
	case memTableSemantic:
		return strings.TrimSpace(mapString(content, "key") + ": " + mapString(content, "value"))
	case memTableKnowledge:
		return strings.TrimSpace(mapString(content, "subject") + " " + mapString(content, "relation") + " " + mapString(content, "object"))
	case memTableEpisodic, memTableWorking:
		return mapString(content, "content")
	case memTableRelationship:
		return strings.TrimSpace(mapString(content, "entity_name") + ": " + mapString(content, "interaction_summary"))
	case memTableProcedural:
		return mapString(content, "name")
	default:
		b, _ := json.Marshal(content)
		return string(b)
	}
}

// mapString reads a key from a scanned content map as a string, tolerating the
// driver's native column types.
func mapString(content map[string]any, key string) string {
	v, ok := content[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// scanToMap scans a single row into a string map using the given column names.
func scanToMap(row *sql.Row, columns []string) (map[string]any, error) {
	values := make([]any, len(columns))
	ptrs := make([]any, len(columns))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := row.Scan(ptrs...); err != nil {
		return nil, err
	}
	result := make(map[string]any, len(columns))
	for i, col := range columns {
		result[strings.TrimSpace(col)] = values[i]
	}
	return result, nil
}

// BuildMemoryIndex generates the top-N memory index for system prompt injection.
// Returns a compact list of memory references the agent can use with recall_memory.
//
// When query is non-empty, the index is query-aware: FTS-matched entries are
// injected first (up to limit/3), then the remaining slots are filled with the
// tier-priority top-N. This ensures the model sees relevant entries for the
// current query, not just a static global top-N.
// memoryIndexEntry is one row of the injected memory index.
type memoryIndexEntry struct {
	id       string
	table    string
	sourceID string
	summary  string
	category string
	// provenance says where the durable row came from. Empty for tiers that do not record it; the
	// renderer discloses only non-asserted provenance, so empty is silent.
	provenance string
}

func BuildMemoryIndex(ctx context.Context, store *db.Store, limit int, query ...string) string {
	if store == nil || limit <= 0 {
		return ""
	}

	seen := make(map[string]struct{})
	var entries []memoryIndexEntry

	// Query-aware injection: if we have a query, FTS-match entries go first.
	q := ""
	if len(query) > 0 {
		q = query[0]
	}
	if q != "" {
		entries = appendQueryMatchedIndexEntries(ctx, store, q, limit, seen, entries)
	}

	// Fill remaining slots with tier-priority top-N (Rust parity: top_entries).
	entries = appendTierPriorityIndexEntries(ctx, store, limit, seen, entries)
	entries = filterBenchmarkIndexEntries(ctx, store, entries)

	return renderMemoryIndex(entries)
}

func filterBenchmarkIndexEntries(ctx context.Context, store *db.Store, entries []memoryIndexEntry) []memoryIndexEntry {
	if !strings.EqualFold(strings.TrimSpace(core.ChannelLabelFromCtx(ctx)), "benchmark") || store == nil || len(entries) == 0 {
		return entries
	}
	byTable := make(map[string][]string)
	for _, e := range entries {
		if e.table != "" && e.sourceID != "" {
			byTable[e.table] = append(byTable[e.table], e.sourceID)
		}
	}
	originsByTable := make(map[string]map[string]db.MemoryOriginRow, len(byTable))
	for table, ids := range byTable {
		originsByTable[table] = db.LookupMemoryOrigins(ctx, store, table, ids)
	}
	curSession := strings.TrimSpace(core.SessionIDFromCtx(ctx))
	out := make([]memoryIndexEntry, 0, len(entries))
	for _, e := range entries {
		if orig, ok := originsByTable[e.table][e.sourceID]; ok {
			if db.IsBenchmarkScopeKey(orig.ScopeKey) && (curSession == "" || orig.SessionID != curSession) {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// appendQueryMatchedIndexEntries adds query-aware FTS/summary matches ahead of
// the tier-priority fill, deduplicating against seen.
func appendQueryMatchedIndexEntries(ctx context.Context, store *db.Store, q string, limit int, seen map[string]struct{}, entries []memoryIndexEntry) []memoryIndexEntry {
	querySlots := limit / 3
	if querySlots < 3 {
		querySlots = 3
	}

	// Strategy 1: Search memory_index summaries directly (catches obsidian,
	// semantic, and any tier regardless of FTS coverage).
	likePattern := "%" + q + "%"
	idxScope, idxArgs := scopeSQLForIndexed(ctx, "memory_index.source_table", "memory_index.source_id")
	rows, err := store.QueryContext(ctx,
		`SELECT id, source_table, source_id, summary, COALESCE(category, ''), `+memoryProvenanceSelect("memory_index")+`
		 FROM memory_index
		 WHERE confidence > 0.1
		   AND source_table != 'system'
		   `+activeMemoryIndexSourceFilter("memory_index")+`
		   AND summary LIKE ?`+toolNoiseFilter()+idxScope+`
		 ORDER BY confidence DESC, created_at DESC
		 LIMIT ?`,
		append(append([]any{likePattern}, idxArgs...), querySlots)...)
	if err == nil {
		for rows.Next() {
			var e memoryIndexEntry
			if rows.Scan(&e.id, &e.table, &e.sourceID, &e.summary, &e.category, &e.provenance) != nil {
				continue
			}
			if _, dup := seen[e.id]; !dup {
				seen[e.id] = struct{}{}
				entries = append(entries, e)
			}
		}
		_ = rows.Close()
	}

	// Strategy 2: FTS5 MATCH on memory_fts -> JOIN to memory_index
	// (catches content matches not visible in the summary).
	if len(entries) < querySlots {
		ftsQuery := db.SanitizeFTSQuery(q)
		if ftsQuery != "" {
			remaining := querySlots - len(entries)
			ftsScope, ftsArgs := scopeSQLForIndexed(ctx, "mi.source_table", "mi.source_id")
			// After migration 037, memory_fts uses full table names matching memory_index.
			rows, err = store.QueryContext(ctx,
				`SELECT DISTINCT mi.id, mi.source_table, mi.source_id, mi.summary, COALESCE(mi.category, ''), `+memoryProvenanceSelect("mi")+`
				 FROM memory_fts fts
				 JOIN memory_index mi ON mi.source_table = fts.source_table AND mi.source_id = fts.source_id
				 WHERE memory_fts MATCH ?
				   AND mi.confidence > 0.1
				   AND mi.source_table != 'system'
				   `+activeMemoryIndexSourceFilter("mi")+toolNoiseFilter()+ftsScope+`
				 LIMIT ?`,
				append(append([]any{ftsQuery}, ftsArgs...), remaining)...)
			if err == nil {
				for rows.Next() {
					var e memoryIndexEntry
					if rows.Scan(&e.id, &e.table, &e.sourceID, &e.summary, &e.category, &e.provenance) != nil {
						continue
					}
					if _, dup := seen[e.id]; !dup {
						seen[e.id] = struct{}{}
						entries = append(entries, e)
					}
				}
				_ = rows.Close()
			}
		}
	}
	return entries
}

// renderMemoryIndex formats the collected entries into the injected index block.
func renderMemoryIndex(entries []memoryIndexEntry) string {
	if len(entries) == 0 {
		return ""
	}

	var lines []string
	for _, e := range entries {
		// Disclosed on the entry itself, where it is read, not in a legend at the top the reader
		// must carry down the list. Asserted content stays silent: a marker on every line is noise
		// that trains the reader to skip it, and then it stops working for the lines that need it.
		suffix := ""
		if prov := memory.Provenance(e.provenance); prov.NeedsDisclosure() {
			suffix = " " + prov.Disclosure()
		}
		if e.category != "" {
			lines = append(lines, fmt.Sprintf("- [%s] %s (recall: %s)%s", e.category, e.summary, e.id, suffix))
		} else {
			lines = append(lines, fmt.Sprintf("- %s (recall: %s)%s", e.summary, e.id, suffix))
		}
	}
	return "[Memory Index: call recall_memory(id) for full detail, or recall_memory(topic) to search]\n" +
		strings.Join(lines, "\n") +
		"\n\nWhen asked about a specific topic, person, or past event: first scan this index " +
		"for relevant entries and call recall_memory(id). If nothing matches, call " +
		"recall_memory with the topic to search the full memory store. " +
		"NEVER fabricate, synthesize, or guess at memory content."
}

// memoryProvenanceSelect resolves a memory_index row's provenance from whichever durable tier owns
// it. memory_index is a projection carrying no provenance of its own, so the value is read from the
// source -- HERE, in one shared expression, rather than at each query site.
//
// That matters more than it looks. There are THREE index query paths (LIKE, FTS, tier-priority) and
// a disclosure present on some of them is the same as no disclosure at all: the model would see the
// marker sometimes and learn nothing from its absence. Writing this fix the obvious way found two of
// the three; the compiler found the third.
func memoryProvenanceSelect(alias string) string {
	return fmt.Sprintf(`COALESCE(
		 (SELECT sm.provenance FROM semantic_memory sm WHERE sm.id = %s.source_id),
		 (SELECT pm.provenance FROM procedural_memory pm WHERE pm.id = %s.source_id),
		 '')`, alias, alias)
}

func activeMemoryIndexSourceFilter(alias string) string {
	return fmt.Sprintf(`
		   AND (
		     %s.source_table NOT IN ('semantic_memory', 'semantic', 'episodic_memory', 'episodic')
		     OR (
		       %s.source_table IN ('semantic_memory', 'semantic')
		       AND EXISTS (
		         SELECT 1 FROM semantic_memory sm
		          WHERE sm.id = %s.source_id
		            AND sm.memory_state = 'active'
		       )
		     )
		     OR (
		       %s.source_table IN ('episodic_memory', 'episodic')
		       AND EXISTS (
		         SELECT 1 FROM episodic_memory em
		          WHERE em.id = %s.source_id
		            AND em.memory_state IN ('active', 'promoted')
		       )
		     )
		   )`, alias, alias, alias, alias, alias)
}

// toolNoiseFilter returns SQL AND clauses that exclude tool-output noise from the memory index.
// Extracted for reuse across index queries.
func toolNoiseFilter() string {
	return `
		   AND NOT (summary LIKE 'Executed %: {%' AND summary LIKE '%[]%')
		   AND NOT (summary LIKE 'Executed %: error:%')
		   AND NOT (summary LIKE 'Executed %: %"count": 0%')
		   AND NOT (summary LIKE 'Used tool %: Error:%')
		   AND NOT (summary LIKE '%: Error: Policy denied%')
		   AND NOT (summary LIKE 'search_files: no matches%')
		   AND NOT (summary LIKE 'bash: %')
		   AND NOT (summary LIKE 'get_runtime_context:%')
		   AND NOT (summary LIKE 'get_memory_stats:%')
		   AND NOT (summary LIKE 'introspect:%')
		   AND NOT (summary LIKE 'query_table:%')`
}

// normalizeQueries merges the batch and single-query forms into one de-duplicated, order-preserving
// list, capped at max. Order is preserved because the agent asked in the order it reasons in, and
// the answers are easier to use back in that order.
func normalizeQueries(queries []string, single string, maxLen int) []string {
	if maxLen <= 0 {
		maxLen = core.DefaultMemoryRecallBatchMax
	}
	seen := make(map[string]bool, len(queries)+1)
	out := make([]string, 0, len(queries)+1)
	add := func(q string) {
		q = strings.TrimSpace(q)
		key := strings.ToLower(q)
		if q == "" || seen[key] || len(out) >= maxLen {
			return
		}
		seen[key] = true
		out = append(out, q)
	}
	for _, q := range queries {
		add(q)
	}
	add(single)
	return out
}

// recallBatch answers several topics in one call, each labelled with the query that produced it so
// the agent can tell which answer belongs to which question.
//
// A topic that finds nothing is reported as empty rather than omitted. Silently dropping it would
// make a missing fact indistinguishable from one that was never asked for, and the agent would have
// no way to know it still lacks something.
func (t *MemoryRecallTool) recallBatch(ctx context.Context, queries []string, limit int, tctx *Context) *Result {
	var b strings.Builder
	facts := make([]map[string]json.RawMessage, 0, len(queries))
	outside := false
	found := 0
	for _, q := range queries {
		results := filterBenchmarkOrigins(searchMemories(ctx, t.store, q, limit), tctx)
		outside = outside || anyOutsideRow(results)
		if len(results) > 0 {
			found++
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(renderMemoryResults(q, results))
		if env := buildMemoryFactEnvelope(results); env != nil {
			qj, _ := json.Marshal(q)
			facts = append(facts, map[string]json.RawMessage{"query": qj, "facts": env})
		}
	}
	log.Debug().Int("queries", len(queries)).Int("with_results", found).
		Msg("batched memory recall answered several topics in one call")
	meta, err := json.Marshal(map[string]any{"batch": facts, "queries": len(queries), "answered": found})
	if err != nil {
		meta = nil // the answers matter; a metadata encoding failure must not lose them
	}
	return &Result{Output: b.String(), Metadata: meta, Source: "builtin", OutsideAuthor: outside}
}

// recalledRowOutside reports whether a row recalled by id holds text an outside author wrote, so
// the result limits the turn (KOP-311, dreaming plan F6). db.RowIsOutside knows each table's test.
// A failed lookup fails closed.
func (t *MemoryRecallTool) recalledRowOutside(ctx context.Context, table, id string) bool {
	outside, err := db.NewFactRepository(t.store).RowIsOutside(ctx, table, id)
	if err != nil {
		log.Warn().Err(err).Str("table", table).Str("id", id).Msg("recall: could not read whether a row is outside text; it limits the turn")
		return true
	}
	return outside
}
