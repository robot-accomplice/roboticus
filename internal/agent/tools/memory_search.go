package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// memResult is one retrieved memory candidate. SourceTable/Category are internal
// (used to shape Content upstream and to record machine-only facts); they are
// never rendered into model-facing output.
type memResult struct {
	SourceTable string `json:"source_table"`
	SourceID    string `json:"source_id"`
	Content     string `json:"content"`
	Category    string `json:"category,omitempty"`
}

const memoryPreviewCap = 300 // ceiling for a single preview line

// truncateRunesSafe truncates s to at most maxBytes, walking back to a UTF-8
// rune boundary so a multi-byte rune is never split into invalid UTF-8.
func truncateRunesSafe(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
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
	rows, err := store.QueryContext(ctx,
		`SELECT content, source_table, source_id, category
		 FROM memory_fts WHERE memory_fts MATCH ? LIMIT ?`,
		ftsQuery, limit*2)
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

// appendLikeMemoryMatches runs the LIKE fallback across tiers not strongly
// surfaced by FTS (knowledge_facts, relationship_memory, procedural_memory),
// deduplicating against seen.
func appendLikeMemoryMatches(ctx context.Context, store *db.Store, query string, limit int, seen map[string]struct{}, results []memResult) []memResult {
	likePattern := "%" + query + "%"

	collect := func(rows *sql.Rows) {
		for rows.Next() {
			var r memResult
			if rows.Scan(&r.SourceTable, &r.SourceID, &r.Content, &r.Category) != nil {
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

	remaining := limit - len(results)
	rows, err := store.QueryContext(ctx,
		`SELECT 'knowledge_facts', id,
		   subject || ' ' || relation || ' ' || object,
		   'graph'
		 FROM knowledge_facts
		 WHERE subject LIKE ? OR relation LIKE ? OR object LIKE ?
		 LIMIT ?`, likePattern, likePattern, likePattern, remaining)
	if err == nil {
		collect(rows)
	}

	// Relationship memory (not in FTS).
	remaining = limit - len(results)
	rows, err = store.QueryContext(ctx,
		`SELECT 'relationship_memory', id,
		   entity_name || ' (trust=' || CAST(trust_score AS TEXT) || ', interactions=' || CAST(interaction_count AS TEXT) || '): ' || COALESCE(interaction_summary, ''),
		   ''
		 FROM relationship_memory
		 WHERE entity_name LIKE ? OR interaction_summary LIKE ?
		 LIMIT ?`, likePattern, likePattern, remaining)
	if err == nil {
		collect(rows)
	}

	// Procedural memory (not in FTS).
	if len(results) < limit {
		remaining = limit - len(results)
		rows, err = store.QueryContext(ctx,
			`SELECT 'procedural_memory', id,
			   name || ' (' || CAST(success_count AS TEXT) || ' success, ' || CAST(failure_count AS TEXT) || ' fail)',
			   ''
			 FROM procedural_memory WHERE name LIKE ? OR steps LIKE ?
			 LIMIT ?`, likePattern, likePattern, remaining)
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

// EmptyRecallSignal is the model-facing Output for a topic recall that matched
// nothing. It is a minimal, non-imperative status token by design: it carries no
// directive prose, because a weak model that reflects tool output verbatim would
// otherwise echo steering as its user-facing answer. This is the sibling of the
// v1.3.10 populated-branch answer-fidelity RCA — the worst case here was literally
// emitting "do not tell the user that a memory lookup failed". The persistent
// guidance for how to behave on an empty recall lives in the recall_memory tool
// Description (see memory_recall.go), delivered every turn rather than as
// reflectable per-result Output.
//
// It must remain recognizable to the negative-tool-output detectors that key off
// the shared "no matching" token: synthesizeProactiveActionNoEvidenceResult
// (internal/agent/loop_synthesize.go), and the hygiene / classify filters
// (internal/db/hygiene.go, internal/agent/memory/manager_classify.go) that stop an
// empty recall from being persisted as memory or mistaken for real evidence.
// Change the wording only in lockstep with those detectors.
const EmptyRecallSignal = "(no matching memory)"

// renderMemoryResults turns candidates into a legible, de-tiered, ranked list.
// The FTS triggers already store value-shaped content per tier
// (semantic -> "category key: value", knowledge_facts -> "subject relation
// object", ...), so no per-tier switch is needed: render Content as a line.
//
// The populated result carries values ONLY — no narration header and no
// imperative preamble. A weak model reflects tool-result imperatives back as
// its user-facing answer (observed: "Found N memories matching Q. Answer
// directly from the values below; call recall_memory ..." echoed verbatim
// instead of the real answer). The "answer directly / recall id for more
// detail" guidance is system-framed in the recall_memory tool Description, so
// it must not be duplicated into the echo-prone Output here.
func renderMemoryResults(query string, results []memResult) string {
	if len(results) == 0 {
		return EmptyRecallSignal
	}
	var b strings.Builder
	for i, r := range results {
		preview := strings.TrimSpace(r.Content)
		if len(preview) > memoryPreviewCap {
			// Rune-safe cut: LIKE-fallback content is not pre-truncated, so a
			// raw byte slice here could split a multi-byte rune into invalid
			// UTF-8 (matches the FTS path in appendFTSMemoryMatches).
			preview = truncateRunesSafe(preview, memoryPreviewCap) + "..."
		}
		fmt.Fprintf(&b, "%d. %s (recall id: %s)\n", i+1, preview, r.SourceID)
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
