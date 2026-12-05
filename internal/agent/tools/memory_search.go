package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/memory"
	"kopos/internal/db"
	"kopos/internal/textutil"
)

// memResult is one retrieved memory candidate. SourceTable/Category are internal
// (used to shape Content upstream and to record machine-only facts); they are
// never rendered into model-facing output.
type memResult struct {
	SourceTable string `json:"source_table"`
	SourceID    string `json:"source_id"`
	Content     string `json:"content"`
	Category    string `json:"category,omitempty"`
	// Provenance says where the row came from, and it is carried HERE rather than looked up at
	// render time because the renderer no longer has the store. Empty means the source table
	// records no provenance, which reads as asserted and stays silent -- see memory.Provenance.
	Provenance string `json:"provenance,omitempty"`
}

const memoryPreviewCap = 300 // ceiling for a single preview line

// truncateRunesSafe truncates s to at most maxBytes, walking back to a UTF-8
// rune boundary so a multi-byte rune is never split into invalid UTF-8.
func truncateRunesSafe(s string, maxBytes int) string {
	// Delegates: this used to be one of THREE private implementations of one rule, in three
	// packages, using three techniques. That drift is what left 24 other sites unfixed -- a
	// helper the next author cannot find is a helper they will write again. See KOP-142 (#378).
	return textutil.TruncateBytes(s, maxBytes)
}

// searchMemories runs the FTS5 + LIKE retrieval used by recall-by-topic. It is
// the single search implementation; recall_memory's id-miss fallback and its
// empty-args path both call it. limit<=0 || limit>25 is normalized to 10.
//
// The matched entries have their index confidence reinforced (+0.1, capped at
// 1.0) because active recall should prevent decay.
func searchMemories(ctx context.Context, store *db.Store, query string, limit int) []memResult {
	if store == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	if limit <= 0 || limit > 25 {
		limit = 10
	}

	var results []memResult
	seen := make(map[string]struct{})

	// Leg 1: FTS5 MATCH on memory_fts.
	results = appendFTSMemoryMatches(ctx, store, query, limit, seen, results)

	// Leg 2: LIKE fallback for tiers not surfaced strongly enough via FTS
	// and as backup if FTS returned few results.
	if len(results) < limit {
		results = appendLikeMemoryMatches(ctx, store, query, limit, seen, results)
	}

	// The FTS leg cannot select provenance (memory_fts does not carry it), so it is filled in here,
	// once, for whatever both legs produced. Doing it after the legs rather than inside them keeps
	// it to one query per source table instead of one per hit.
	backfillProvenance(ctx, store, results)

	reinforceMemoryConfidence(ctx, store, results)

	return results
}

// appendFTSMemoryMatches runs the FTS5 MATCH leg, deduplicating against seen and
// capping at limit.
func appendFTSMemoryMatches(ctx context.Context, store *db.Store, query string, limit int, seen map[string]struct{}, results []memResult) []memResult {
	ftsQuery := db.SanitizeFTSQuery(query)
	if ftsQuery == "" {
		return results
	}
	scopeSQL, scopeArgs := scopeSQLForIndexed(ctx, "memory_fts.source_table", "memory_fts.source_id")
	rows, err := store.QueryContext(ctx,
		`SELECT content, source_table, source_id, category
		 FROM memory_fts WHERE memory_fts MATCH ?`+scopeSQL+` LIMIT ?`,
		append(append([]any{ftsQuery}, scopeArgs...), limit*2)...)
	if err != nil {
		log.Debug().Err(err).Str("query", ftsQuery).Msg("searchMemories: FTS5 failed")
		return results
	}
	for rows.Next() {
		var r memResult
		if rows.Scan(&r.Content, &r.SourceTable, &r.SourceID, &r.Category) != nil {
			continue
		}
		key := r.SourceTable + "|" + r.SourceID
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		// Truncate content preview rune-safely: a byte-slice cut that split a
		// multi-byte rune wrote invalid UTF-8 into a model-facing preview.
		if len(r.Content) > memoryPreviewCap {
			r.Content = truncateRunesSafe(r.Content, memoryPreviewCap) + "..."
		}
		results = append(results, r)
		if len(results) >= limit {
			break
		}
	}
	_ = rows.Close()
	return results
}

// backfillProvenance fills in provenance for rows that came from the FTS index.
//
// memory_fts carries content, source_table, source_id and category -- no provenance -- so the FTS
// leg cannot select it and must ask the source tables afterwards. Only semantic_memory and
// procedural_memory record provenance (migration 095); anything else keeps the empty value, which
// reads as asserted and stays silent.
//
// One query PER TABLE, not per row: state.db is always contended, and a recall that issued a
// lookup for every hit would hold the read side open across the whole result set.
func backfillProvenance(ctx context.Context, store *db.Store, results []memResult) {
	byTable := map[string][]string{}
	for _, r := range results {
		switch r.SourceTable {
		case "semantic_memory", "procedural_memory":
			if r.Provenance == "" {
				byTable[r.SourceTable] = append(byTable[r.SourceTable], r.SourceID)
			}
		}
	}
	for table, ids := range byTable {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		// The table name is not user input: it comes from the closed switch above, so this
		// interpolation cannot carry a caller's string into SQL.
		rows, err := store.QueryContext(ctx,
			`SELECT id, COALESCE(provenance, '') FROM `+table+` WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			// A failed lookup must not silently downgrade a distilled row to "asserted" by
			// omission. Say so, and leave the value empty rather than inventing one.
			log.Debug().Err(err).Str("table", table).
				Msg("recall: could not read provenance; those entries will not carry a disclosure")
			continue
		}
		found := map[string]string{}
		for rows.Next() {
			var id, prov string
			if rows.Scan(&id, &prov) == nil {
				found[id] = prov
			}
		}
		_ = rows.Close()
		for i := range results {
			if results[i].SourceTable == table && results[i].Provenance == "" {
				results[i].Provenance = found[results[i].SourceID]
			}
		}
	}
}

// appendLikeMemoryMatches runs the LIKE fallback across tiers not strongly
// surfaced by FTS (knowledge_facts, relationship_memory, procedural_memory),
// deduplicating against seen.
func appendLikeMemoryMatches(ctx context.Context, store *db.Store, query string, limit int, seen map[string]struct{}, results []memResult) []memResult {
	likePattern := "%" + query + "%"

	collect := func(rows *sql.Rows) {
		for rows.Next() {
			var r memResult
			if rows.Scan(&r.SourceTable, &r.SourceID, &r.Content, &r.Category, &r.Provenance) != nil {
				continue
			}
			key := r.SourceTable + "|" + r.SourceID
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			results = append(results, r)
		}
		_ = rows.Close()
	}

	kfScope, kfArgs := scopeSQLForTable(ctx, "knowledge_facts", "knowledge_facts.id")
	relScope, relArgs := scopeSQLForTable(ctx, "relationship_memory", "relationship_memory.id")
	procScope, procArgs := scopeSQLForTable(ctx, "procedural_memory", "procedural_memory.id")

	remaining := limit - len(results)
	rows, err := store.QueryContext(ctx,
		`SELECT 'knowledge_facts', id,
		   subject || ' ' || relation || ' ' || object,
		   'graph', ''
		 FROM knowledge_facts
		 WHERE (subject LIKE ? OR relation LIKE ? OR object LIKE ?)`+kfScope+`
		 LIMIT ?`,
		append(append([]any{likePattern, likePattern, likePattern}, kfArgs...), remaining)...)
	if err == nil {
		collect(rows)
	}

	// Relationship memory (not in FTS).
	remaining = limit - len(results)
	rows, err = store.QueryContext(ctx,
		`SELECT 'relationship_memory', id,
		   entity_name || ' (trust=' || CAST(trust_score AS TEXT) || ', interactions=' || CAST(interaction_count AS TEXT) || '): ' || COALESCE(interaction_summary, ''),
		   '', ''
		 FROM relationship_memory
		 WHERE (entity_name LIKE ? OR interaction_summary LIKE ?)`+relScope+`
		 LIMIT ?`,
		append(append([]any{likePattern, likePattern}, relArgs...), remaining)...)
	if err == nil {
		collect(rows)
	}

	// Procedural memory (not in FTS).
	if len(results) < limit {
		remaining = limit - len(results)
		rows, err = store.QueryContext(ctx,
			`SELECT 'procedural_memory', id,
			   name || ' (' || CAST(success_count AS TEXT) || ' success, ' || CAST(failure_count AS TEXT) || ' fail)',
			   '', COALESCE(provenance, '')
			 FROM procedural_memory WHERE (name LIKE ? OR steps LIKE ?)`+procScope+`
			 LIMIT ?`,
			append(append([]any{likePattern, likePattern}, procArgs...), remaining)...)
		if err == nil {
			collect(rows)
		}
	}
	return results
}

// reinforceMemoryConfidence bumps index confidence on matched entries so active
// recall prevents decay.
func reinforceMemoryConfidence(ctx context.Context, store *db.Store, results []memResult) {
	for _, r := range results {
		_, _ = store.ExecContext(ctx,
			`UPDATE memory_index SET confidence = MIN(1.0, confidence + 0.1), last_verified = datetime('now')
			 WHERE source_table = ? AND source_id = ?`, r.SourceTable, r.SourceID)
	}
}

// emptyRecallSignal is the neutral, non-imperative marker renderMemoryResults returns when a
// topic recall matches nothing. It is a MACHINE signal, not user-facing prose: the behavioral
// guidance for the empty case (answer from the current conversation/context; do not report a
// lookup failure to the user) lives in MemoryRecallTool.Description() — the schema the model
// reads as instruction — so a weak local model cannot echo an in-result imperative verbatim to
// the user. This closes the empty-branch half of the same echo vector the non-empty branch was
// de-scaffolded for (v1.3.10 soak RCA continuity_after_blocked_execution).
const emptyRecallSignal = "recall_empty"

// recalledToolOutputTag marks a recalled tool_event value: the start of an earlier tool output,
// kept by memory. The model reads it as what it is. StripMemoryRecallEnvelope drops it, because it
// never passed that tool's own filters and so is no answer to the user (turn 4576f425, 2026-12-05).
const recalledToolOutputTag = "[tool output] "

// renderMemoryResults turns candidates into a legible, de-tiered, ranked list.
// The FTS triggers already store value-shaped content per tier
// (semantic -> "category key: value", knowledge_facts -> "subject relation
// object", ...), so no per-tier switch is needed: render Content as a line.
func renderMemoryResults(query string, results []memResult) string {
	if len(results) == 0 {
		return fmt.Sprintf("%s: no stored memory matched %q (internal lookup only).", emptyRecallSignal, query)
	}
	var b strings.Builder
	// Present recalled memories as DATA, not as an imperative preamble. A weak local
	// model echoes an in-result instruction ("Answer directly from the values below; ...")
	// verbatim as its user-facing answer instead of using it as background (found via the
	// v1.3.10 soak RCA: continuity_after_blocked_execution). The how-to-use guidance
	// ("answer from these directly; fetch more via a recall id") lives in the tool
	// description (schema the model reads, not content it parrots), so dropping it here
	// removes the echo vector without losing the guidance.
	fmt.Fprintf(&b, "recall_memory found %d stored value(s) for %q:\n", len(results), query)
	for i, r := range results {
		preview := strings.TrimSpace(r.Content)
		if len(preview) > memoryPreviewCap {
			// Rune-safe cut: LIKE-fallback tiers (relationship/procedural/knowledge_facts)
			// are NOT pre-truncated like the FTS path (line 99), so a raw byte slice here
			// could split a multi-byte rune into invalid UTF-8 in model-facing output.
			preview = truncateRunesSafe(preview, memoryPreviewCap) + "..."
		}
		// Disclosed on the entry itself, matching the memory index exactly. This path is the one
		// the tool description calls the way to "answer from directly", so an undisclosed
		// distilled row here is read as trustworthy as an operator-asserted one -- which is the
		// cross-session injection persistence KOP-109 (#343) exists to contain.
		suffix := ""
		if prov := memory.Provenance(r.Provenance); prov.NeedsDisclosure() {
			suffix = " " + prov.Disclosure()
		}
		if r.Category == memory.ToolEventClassification {
			preview = recalledToolOutputTag + preview
		}
		fmt.Fprintf(&b, "%d. %s (recall id: %s)%s\n", i+1, preview, r.SourceID, suffix)
	}
	return strings.TrimRight(b.String(), "\n")
}

// memoryFactEnvelope is the machine-only fact side-channel carried in
// Result.Metadata. Distinct shape so existing metadata consumers
// (ParseInspectionProof / ParseArtifactProof / ReplayFingerprintForResult)
// return not-ok on it.
type memoryFactEnvelope struct {
	Facts []memoryFact `json:"memory_facts"`
}

type memoryFact struct {
	Subject string `json:"subject"`
	Value   string `json:"value"`
	Source  string `json:"source"` // internal tier — machine-only, never shown to the model
}

// buildMemoryFactEnvelope serializes up to 5 candidates into the machine-only
// fact envelope. Returns nil when there is nothing to carry.
func buildMemoryFactEnvelope(results []memResult) json.RawMessage {
	if len(results) == 0 {
		return nil
	}
	env := memoryFactEnvelope{}
	for _, r := range results {
		subj := r.Category
		if subj == "" {
			subj = r.SourceTable
		}
		env.Facts = append(env.Facts, memoryFact{Subject: subj, Value: r.Content, Source: r.SourceTable})
		if len(env.Facts) >= 5 {
			break
		}
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// StripMemoryRecallEnvelope removes renderMemoryResults' self-narrating envelope, returning only
// the recalled values. It returns "" when there is nothing but narration.
//
// It lives here, beside the function that writes that envelope, because it has to know the exact
// format: a header line, then numbered "N. value (recall id: X)" entries. Anywhere else it would be
// a guess about another file's output that drifts silently the first time the format changes.
//
// Needed because the envelope is written for the MODEL and was reaching the USER. The header and
// the empty-signal are the memory subsystem describing its own lookup; neither is an answer to
// anything a user asked. This is the second time this shape has been fixed here -- the first was
// v1.3.10, when a weak local model echoed an in-result imperative verbatim as its reply, which is
// why the guidance moved into the tool description. The echo no longer needs a model: the finalize
// fallback joins tool output into prose directly when the model produced none.
func StripMemoryRecallEnvelope(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || strings.HasPrefix(trimmed, emptyRecallSignal) {
		return ""
	}
	// A LOOKUP MISS carries no recalled values, whatever prefix it arrives with. The id-miss
	// path now emits the empty signal above, but this form shipped as a user's answer before
	// it did -- "No memory entry with id 'task_status_...'. Recall by topic instead: call
	// recall_memory with a query describing what you need." was the reply to "What is 2+2?
	// One word." (reproduced 2026-08-27). Recognising the narration is this function's whole
	// job, so it is recognised here too rather than relying on one caller's prefix.
	if strings.HasPrefix(trimmed, "No memory entry with id ") {
		return ""
	}
	if strings.HasPrefix(trimmed, recalledOutputPrefix) {
		return stripRecalledOutput(trimmed)
	}
	lines := strings.Split(trimmed, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		l := strings.TrimSpace(line)
		// A recall with several queries returns one block per query, so the empty signal of a
		// missed query can follow a hit (turn 4576f425, 2026-12-05). It is narration wherever it is.
		if l == "" || strings.HasPrefix(l, "recall_memory found ") || strings.HasPrefix(l, emptyRecallSignal) {
			continue
		}
		// "1. value (recall id: abc)" -> "value". The id is a handle for the model to fetch more
		// with; to a reader it is noise that makes a recalled fact look like a database dump.
		if i := strings.Index(l, ". "); i > 0 && i <= 3 && isAllDigits(l[:i]) {
			l = l[i+2:]
		}
		if j := strings.LastIndex(l, " (recall id: "); j > 0 {
			l = l[:j]
		}
		if strings.HasPrefix(l, recalledToolOutputTag) {
			continue
		}
		kept = append(kept, strings.TrimSpace(l))
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
