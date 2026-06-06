package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// MemoryRecallTool allows the agent to look up full content from the memory index.
// The system prompt injects a summary index of top memories; the agent can call
// this tool with an ID to retrieve the complete content.
//
// Matches Rust's memory index injection + recall_memory on-demand pattern.
type MemoryRecallTool struct {
	store *db.Store
}

// NewMemoryRecallTool creates a memory recall tool.
func NewMemoryRecallTool(store *db.Store) *MemoryRecallTool {
	return &MemoryRecallTool{store: store}
}

func (t *MemoryRecallTool) Name() string { return "recall_memory" }
func (t *MemoryRecallTool) Description() string {
	return "Recall from memory by id or by topic. Pass memory_id to fetch a known entry in full, " +
		"or query with a topic/keyword to get a ranked list of matching memories you can answer from " +
		"directly (each lists a recall id for fetching more detail). If you have neither, just call it " +
		"with the topic of the user's question."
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
			"query": {
				"type": "string",
				"description": "Topic, keyword, or phrase to recall by when you don't have a specific id (e.g. 'seat preference', 'deployment window')."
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
		MemoryID string `json:"memory_id"`
		Query    string `json:"query"`
		Limit    int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return &Result{Output: "invalid arguments: " + err.Error()}, nil
	}

	// 1. Precise id wins.
	if strings.TrimSpace(args.MemoryID) != "" {
		if out, ok := t.recallByID(ctx, args.MemoryID); ok {
			return out, nil
		}
		// 2. id miss with no topic: dead end -> retry-by-topic guidance.
		if strings.TrimSpace(args.Query) == "" {
			return &Result{Output: "No memory entry with id '" + args.MemoryID +
				"'. Recall by topic instead: call recall_memory with a query describing what you need.",
				Source: "builtin"}, nil
		}
	}

	// 3. Topic recall (also the path for id-miss-with-query).
	if strings.TrimSpace(args.Query) == "" {
		return &Result{Output: "Provide a memory_id or a query topic to recall.", Source: "builtin"}, nil
	}
	results := searchMemories(ctx, t.store, args.Query, args.Limit)
	return &Result{
		Output:   renderMemoryResults(args.Query, results),
		Metadata: buildMemoryFactEnvelope(results),
		Source:   "builtin",
	}, nil
}

// memoryTableColumns maps each memory tier to the columns recall reads. The map
// and order are shared by the index resolution and the table-scan fallback.
var memoryTableColumns = map[string]string{
	"episodic_memory":     "classification, content, importance, created_at",
	"semantic_memory":     "category, key, value, confidence, created_at",
	"working_memory":      "entry_type, content, importance, created_at",
	"procedural_memory":   "name, steps, success_count, failure_count, created_at",
	"relationship_memory": "entity_name, trust_score, interaction_summary, interaction_count, last_interaction",
	"knowledge_facts":     "subject, relation, object, confidence, updated_at",
}

// memoryTableScanOrder is the tier order used when an id is not registered in
// memory_index and we must scan tiers directly.
var memoryTableScanOrder = []string{
	"episodic_memory", "semantic_memory", "working_memory",
	"procedural_memory", "relationship_memory", "knowledge_facts",
}

// recallByID resolves a single entry to full, de-tiered content. ok=false means
// the id did not resolve (the caller falls back to topic search). The resolved
// tier is captured machine-only in Result.Metadata; the model-facing Output
// carries no tier label.
func (t *MemoryRecallTool) recallByID(ctx context.Context, id string) (*Result, bool) {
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
		r := t.store.QueryRowContext(ctx,
			fmt.Sprintf("SELECT %s FROM %s WHERE id = ?", columns, table), sid)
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

	// Reinforce confidence — active recall prevents decay.
	// Beyond-parity: uses +0.1 (capped at 1.0) instead of resetting to 1.0.
	if _, err := t.store.ExecContext(ctx,
		`UPDATE memory_index SET confidence = MIN(1.0, confidence + 0.1), last_verified = datetime('now')
		 WHERE source_table = ? AND source_id = ?`, sourceTable, sourceID); err != nil {
		log.Warn().Err(err).Str("source", sourceTable).Str("id", sourceID).Msg("recall: confidence reinforce failed")
	}

	// Machine-only fact carries the tier; the model-facing map is de-tiered.
	fact := memResult{
		SourceTable: sourceTable,
		SourceID:    sourceID,
		Content:     shapeRecalledContent(sourceTable, content),
		Category:    mapString(content, "category"),
	}
	delete(content, "source_table")
	content["id"] = sourceID
	b, _ := json.MarshalIndent(content, "", "  ")
	return &Result{
		Output:   string(b),
		Metadata: buildMemoryFactEnvelope([]memResult{fact}),
		Source:   "builtin",
	}, true
}

// shapeRecalledContent builds the value-shaped, machine-only fact content for a
// resolved entry, mirroring the FTS content shape per tier. It feeds the fact
// envelope only and is never shown to the model.
func shapeRecalledContent(sourceTable string, content map[string]any) string {
	switch sourceTable {
	case "semantic_memory":
		return strings.TrimSpace(mapString(content, "key") + ": " + mapString(content, "value"))
	case "knowledge_facts":
		return strings.TrimSpace(mapString(content, "subject") + " " + mapString(content, "relation") + " " + mapString(content, "object"))
	case "episodic_memory", "working_memory":
		return mapString(content, "content")
	case "relationship_memory":
		return strings.TrimSpace(mapString(content, "entity_name") + ": " + mapString(content, "interaction_summary"))
	case "procedural_memory":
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

// MemorySearchTool allows the agent to search memories by topic/keyword.
// This fills a design gap that exists in both Rust and Go: the agent previously
// had no way to find memories by topic — only by ID from the injected index.
//
// Search strategy: FTS5 MATCH on memory_fts, with LIKE fallback across
// episodic, semantic, and relationship tiers for non-FTS-indexed content.
type MemorySearchTool struct {
	store *db.Store
}

// NewMemorySearchTool creates a memory search tool.
func NewMemorySearchTool(store *db.Store) *MemorySearchTool {
	return &MemorySearchTool{store: store}
}

func (t *MemorySearchTool) Name() string { return "search_memories" }
func (t *MemorySearchTool) Description() string {
	return "Search memories by topic or keyword. Use when asked about past conversations, " +
		"specific people, events, or topics — especially when the Memory Index doesn't " +
		"contain what you need. Returns matching memories with IDs you can pass to recall_memory."
}
func (t *MemorySearchTool) Risk() RiskLevel { return RiskSafe }
func (t *MemorySearchTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "Topic, keyword, or phrase to search for (e.g., 'example', 'job offer', 'deployment')"
			},
			"limit": {
				"type": "integer",
				"description": "Maximum results to return (default 10, max 25)"
			}
		},
		"required": ["query"]
	}`)
}

func (t *MemorySearchTool) Execute(ctx context.Context, argsJSON string, tctx *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "memory store not available"}, nil
	}

	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return &Result{Output: "invalid arguments: " + err.Error()}, nil
	}
	if args.Query == "" {
		return &Result{Output: "query is required"}, nil
	}

	results := searchMemories(ctx, t.store, args.Query, args.Limit)
	return &Result{
		Output: renderMemoryResults(args.Query, results),
		Source: "builtin",
	}, nil
}

// BuildMemoryIndex generates the top-N memory index for system prompt injection.
// Returns a compact list of memory references the agent can use with recall_memory.
//
// When query is non-empty, the index is query-aware: FTS-matched entries are
// injected first (up to limit/3), then the remaining slots are filled with the
// tier-priority top-N. This ensures the model sees relevant entries for the
// current query, not just a static global top-N.
func BuildMemoryIndex(ctx context.Context, store *db.Store, limit int, query ...string) string {
	if store == nil || limit <= 0 {
		return ""
	}

	type indexEntry struct {
		id       string
		table    string
		summary  string
		category string
	}
	seen := make(map[string]struct{})
	var entries []indexEntry

	// Query-aware injection: if we have a query, FTS-match entries go first.
	q := ""
	if len(query) > 0 {
		q = query[0]
	}
	if q != "" {
		querySlots := limit / 3
		if querySlots < 3 {
			querySlots = 3
		}

		// Strategy 1: Search memory_index summaries directly (catches obsidian,
		// semantic, and any tier regardless of FTS coverage).
		likePattern := "%" + q + "%"
		rows, err := store.QueryContext(ctx,
			`SELECT id, source_table, summary, COALESCE(category, '')
			 FROM memory_index
			 WHERE confidence > 0.1
			   AND source_table != 'system'
			   `+activeMemoryIndexSourceFilter("memory_index")+`
			   AND summary LIKE ?`+toolNoiseFilter()+`
			 ORDER BY confidence DESC, created_at DESC
			 LIMIT ?`, likePattern, querySlots)
		if err == nil {
			for rows.Next() {
				var e indexEntry
				if rows.Scan(&e.id, &e.table, &e.summary, &e.category) != nil {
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
				// After migration 037, memory_fts uses full table names matching memory_index.
				rows, err = store.QueryContext(ctx,
					`SELECT DISTINCT mi.id, mi.source_table, mi.summary, COALESCE(mi.category, '')
					 FROM memory_fts fts
					 JOIN memory_index mi ON mi.source_table = fts.source_table AND mi.source_id = fts.source_id
					 WHERE memory_fts MATCH ?
					   AND mi.confidence > 0.1
					   AND mi.source_table != 'system'
					   `+activeMemoryIndexSourceFilter("mi")+toolNoiseFilter()+`
					 LIMIT ?`, ftsQuery, remaining)
				if err == nil {
					for rows.Next() {
						var e indexEntry
						if rows.Scan(&e.id, &e.table, &e.summary, &e.category) != nil {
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
	}

	// Fill remaining slots with tier-priority top-N (Rust parity: top_entries).
	remaining := limit - len(entries)
	if remaining > 0 {
		rows, err := store.QueryContext(ctx,
			`SELECT id, source_table, summary, COALESCE(category, '') FROM memory_index
			 WHERE confidence > 0.1
			   AND source_table != 'system'
			   `+activeMemoryIndexSourceFilter("memory_index")+toolNoiseFilter()+`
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
			 LIMIT ?`, remaining+10) // fetch extra to account for dedup
		if err == nil {
			for rows.Next() {
				var e indexEntry
				if rows.Scan(&e.id, &e.table, &e.summary, &e.category) != nil {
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
	}

	if len(entries) == 0 {
		return ""
	}

	var lines []string
	for _, e := range entries {
		if e.category != "" {
			lines = append(lines, fmt.Sprintf("- [%s|%s] %s (recall: %s)", e.table, e.category, e.summary, e.id))
		} else {
			lines = append(lines, fmt.Sprintf("- [%s] %s (recall: %s)", e.table, e.summary, e.id))
		}
	}
	return "[Memory Index — call recall_memory(id) or search_memories(query) for details]\n" +
		strings.Join(lines, "\n") +
		"\n\nWhen asked about a specific topic, person, or past event: first scan this index " +
		"for relevant entries and call recall_memory(id). If nothing matches, call " +
		"search_memories(query) to search the full memory store. " +
		"NEVER fabricate, synthesize, or guess at memory content."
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
