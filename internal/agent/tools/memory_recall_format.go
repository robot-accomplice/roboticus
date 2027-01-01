// Code organization: part of package tools, split from memory_recall.go (~500-line cap):
// memory index rendering, provenance SQL filter fragments, and query normalization.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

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
	const maxInitCap = 1024
	initCap := len(queries)
	if initCap > maxLen {
		initCap = maxLen
	}
	if initCap < 0 {
		initCap = 0
	} else if initCap > maxInitCap {
		initCap = maxInitCap
	}
	seen := make(map[string]bool, initCap+1)
	out := make([]string, 0, initCap+1)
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

// capRecallOutput bounds a recall_memory output in bytes (0 = DefaultMemoryRecallMaxOutputBytes,
// negative disables capping) at a UTF-8 rune boundary with an explicit narrowing hint.
func capRecallOutput(out string, configuredMaxBytes int) string {
	if configuredMaxBytes < 0 {
		return out
	}
	maxBytes := configuredMaxBytes
	if maxBytes == 0 {
		maxBytes = core.DefaultMemoryRecallMaxOutputBytes
	}
	if len(out) <= maxBytes {
		return out
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(out[cut]) {
		cut--
	}
	return out[:cut] + fmt.Sprintf("\n[truncated at %d of %d bytes; narrow your query or fetch a specific memory_id]", cut, len(out))
}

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
		meta = nil
	}
	return &Result{Output: b.String(), Metadata: meta, Source: "builtin", OutsideAuthor: outside}
}

func (t *MemoryRecallTool) recalledRowOutside(ctx context.Context, table, id string) bool {
	outside, err := db.NewFactRepository(t.store).RowIsOutside(ctx, table, id)
	if err != nil {
		log.Warn().Err(err).Str("table", table).Str("id", id).Msg("recall: could not read whether a row is outside text; it limits the turn")
		return true
	}
	return outside
}
