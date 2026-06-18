// Code organization: part of package memory, split from manager.go (~500-line cap).
package memory

import (
	"context"
	"fmt"
	"hash/fnv"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"strings"

	"github.com/rs/zerolog/log"
)

func (mm *Manager) storeEpisodicMemoryWithImportance(ctx context.Context, classification, content string, importance int) {
	entryID := db.NewID()
	_, err := mm.store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance)
		 VALUES (?, ?, ?, ?)`,
		entryID, classification, content, importance,
	)
	if err != nil {
		log.Warn().Err(err).Msg("failed to store episodic memory")
		return
	}
	mm.autoIndex(ctx, "episodic_memory", entryID, content)
	mm.embedAndStore(ctx, "episodic_memory", entryID, content)
}

// storeSemanticMemory writes to the semantic_memory table with UPSERT.
// When a key is superseded, the old entry is marked stale rather than deleted.
//
// Milestone 3 (canonical knowledge layer):
//   - When an existing key's value changes, bump version and refresh
//     effective_date so retrieval can prefer the latest authoritative
//     revision.
//   - When the new value matches the existing value, leave version alone so
//     idempotent re-writes do not inflate the revision counter.
func (mm *Manager) storeSemanticMemory(ctx context.Context, category, key, value string) {
	entryID := db.NewID()
	_, err := mm.store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, version, effective_date)
		 VALUES (?, ?, ?, ?, 1, datetime('now'))
		 ON CONFLICT(category, key) DO UPDATE SET
		     value = excluded.value,
		     updated_at = datetime('now'),
		     memory_state = 'active',
		     state_reason = NULL,
		     superseded_by = NULL,
		     version = CASE
		         WHEN semantic_memory.value = excluded.value THEN semantic_memory.version
		         ELSE semantic_memory.version + 1
		     END,
		     effective_date = CASE
		         WHEN semantic_memory.value = excluded.value THEN semantic_memory.effective_date
		         ELSE datetime('now')
		     END`,
		entryID, category, key, value,
	)
	if err != nil {
		log.Warn().Err(err).Msg("failed to store semantic memory")
		return
	}
	actualID := entryID
	_ = mm.store.QueryRowContext(ctx,
		`SELECT id FROM semantic_memory WHERE category = ? AND key = ?`,
		category, key,
	).Scan(&actualID)
	mm.autoIndex(ctx, "semantic_memory", actualID, key+": "+value)
	mm.embedAndStore(ctx, "semantic_memory", actualID, key+": "+value)
	mm.extractKnowledgeFacts(ctx, "semantic_memory", actualID, key, value)
}

// MarkSemanticStale marks semantic entries as stale by category and key prefix.
func (mm *Manager) MarkSemanticStale(ctx context.Context, category, keyPrefix, reason string) {
	_, err := mm.store.ExecContext(ctx,
		`UPDATE semantic_memory SET memory_state = 'stale', state_reason = ?
		 WHERE category = ? AND key LIKE ? AND memory_state = 'active'`,
		reason, category, keyPrefix+"%",
	)
	if err != nil {
		log.Warn().Err(err).Msg("failed to mark semantic memory stale")
	}
}

// recordToolStat tracks tool success/failure in the procedural_memory table.
func (mm *Manager) recordToolStat(ctx context.Context, toolName string, success bool) {
	if success {
		if _, err := mm.store.ExecContext(ctx,
			`INSERT INTO procedural_memory (id, name, steps, success_count)
			 VALUES (?, ?, '', 1)
			 ON CONFLICT(name) DO UPDATE SET success_count = success_count + 1, updated_at = datetime('now')`,
			db.NewID(), toolName,
		); err != nil {
			mm.errBus.ReportIfErr(err, "memory", "record_tool_success", core.SevWarning)
		}
	} else {
		if _, err := mm.store.ExecContext(ctx,
			`INSERT INTO procedural_memory (id, name, steps, failure_count)
			 VALUES (?, ?, '', 1)
			 ON CONFLICT(name) DO UPDATE SET failure_count = failure_count + 1, updated_at = datetime('now')`,
			db.NewID(), toolName,
		); err != nil {
			mm.errBus.ReportIfErr(err, "memory", "record_tool_failure", core.SevWarning)
		}
	}
}

// ingestRelationshipsWithTrust extracts entities and sets trust score by turn type (Rust parity).
func (mm *Manager) ingestRelationshipsWithTrust(ctx context.Context, messages []llm.Message, trustScore float64) {
	for _, m := range messages {
		if m.Role != "user" || m.Content == "" {
			continue
		}

		// Extract @mentions or explicit entity references.
		entities := extractEntities(m.Content)
		for _, entity := range entities {
			if _, err := mm.store.ExecContext(ctx,
				`INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_count, last_interaction)
				 VALUES (?, ?, ?, ?, 1, datetime('now'))
				 ON CONFLICT(entity_id) DO UPDATE SET
				   trust_score = MAX(trust_score, ?),
				   interaction_count = interaction_count + 1,
				   last_interaction = datetime('now'),
				   updated_at = datetime('now')`,
				db.NewID(), entity, entity, trustScore, trustScore,
			); err != nil {
				mm.errBus.ReportIfErr(err, "memory", "ingest_relationship", core.SevWarning)
			}
		}
	}
}

// Entity extraction moved to manager_entities.go.

// semanticKey produces a stable, human-readable key for semantic memory UPSERT.
// Format: first 60 chars of content + 8-char FNV hash suffix.
// This ensures exact-content matches dedup via UPSERT while rephrased content
// gets a different key (caught later by contradiction detection).
func semanticKey(content string) string {
	prefix := content
	if len(prefix) > 60 {
		prefix = prefix[:60]
	}
	h := fnv.New32a()
	h.Write([]byte(content))
	return fmt.Sprintf("%s_%08x", prefix, h.Sum32())
}

type extractedFact struct {
	Subject  string
	Relation string
	Object   string
}

var graphRelationPatterns = []struct {
	relation string
	markers  []string
}{
	{relation: "depends_on", markers: []string{" depends on ", " dependent on "}},
	{relation: "owned_by", markers: []string{" owned by ", " owner is "}},
	{relation: "uses", markers: []string{" uses ", " use ", " powered by "}},
	{relation: "blocks", markers: []string{" blocks "}},
	{relation: "blocked_by", markers: []string{" blocked by "}},
	{relation: "causes", markers: []string{" causes "}},
	{relation: "caused_by", markers: []string{" caused by "}},
	{relation: "version_of", markers: []string{" version of "}},
}

func (mm *Manager) extractKnowledgeFacts(ctx context.Context, sourceTable, sourceID, key, value string) {
	if mm.store == nil {
		return
	}
	for _, fact := range extractKnowledgeFacts(key, value) {
		factID := knowledgeFactID(sourceTable, sourceID, fact.Subject, fact.Relation, fact.Object)
		if _, err := mm.store.ExecContext(ctx,
			`INSERT INTO knowledge_facts (id, subject, relation, object, source_table, source_id, confidence)
			 VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET
			   subject = excluded.subject,
			   relation = excluded.relation,
			   object = excluded.object,
			   source_table = excluded.source_table,
			   source_id = excluded.source_id,
			   confidence = excluded.confidence,
			   updated_at = datetime('now')`,
			factID, fact.Subject, fact.Relation, fact.Object, sourceTable, sourceID, 0.75,
		); err != nil {
			mm.errBus.ReportIfErr(err, "memory", "store_knowledge_fact", core.SevWarning)
			continue
		}
		mm.autoIndex(ctx, "knowledge_facts", factID, fact.Subject+" "+fact.Relation+" "+fact.Object)
	}
}

func extractKnowledgeFacts(key, value string) []extractedFact {
	text := strings.TrimSpace(value)
	if text == "" {
		return nil
	}

	subjectHint := strings.TrimSpace(key)
	lower := strings.ToLower(text)
	seen := make(map[string]struct{})
	var facts []extractedFact

	for _, pattern := range graphRelationPatterns {
		for _, marker := range pattern.markers {
			idx := strings.Index(lower, marker)
			if idx < 0 {
				continue
			}
			left := strings.TrimSpace(text[:idx])
			right := strings.TrimSpace(text[idx+len(marker):])
			left = strings.Trim(left, " .,:;")
			right = strings.Trim(right, " .,:;")
			if subjectHint != "" && (left == "" || strings.EqualFold(left, "the system")) {
				left = subjectHint
			}
			if left == "" || right == "" {
				continue
			}
			// Require an entity-shaped subject. The generic " uses "/" use "
			// markers otherwise fire inside coding-exercise prose and chop a
			// sentence into a meaningless triple (production: subject="I'll"
			// relation="uses" object="the ghola tool to retrieve..."; subject="To
			// design a memory-bounded LRU" relation="uses" object="two data
			// structures" — all 38 stored facts were this debris). A subjectHint
			// (the semantic-memory key) supplies a real entity even when the left
			// side is a fragment, so that path is exempt.
			if left != subjectHint && !subjectIsEntityShaped(left) {
				continue
			}
			signature := strings.ToLower(left + "|" + pattern.relation + "|" + right)
			if _, ok := seen[signature]; ok {
				continue
			}
			seen[signature] = struct{}{}
			facts = append(facts, extractedFact{
				Subject:  left,
				Relation: pattern.relation,
				Object:   right,
			})
		}
	}

	return facts
}

// fragmentSubjectStarters are sentence-fragment / prose openers that mark a
// would-be subject as response prose rather than a graph entity. Lowercase;
// matched against the lowercased first word of the candidate subject.
var fragmentSubjectStarters = map[string]struct{}{
	// First-person / second-person / collective pronouns and their contractions.
	"i": {}, "i'll": {}, "i'd": {}, "i'm": {}, "i've": {},
	"we": {}, "we'll": {}, "we'd": {}, "we're": {}, "we've": {},
	"you": {}, "you'll": {}, "you'd": {}, "you're": {}, "you've": {},
	"they": {}, "it": {}, "he": {}, "she": {},
	// Infinitive / clause openers ("To design a memory-bounded LRU ...").
	"to": {}, "and": {}, "but": {}, "so": {}, "then": {}, "if": {}, "because": {},
	"let's": {}, "here's": {}, "there's": {}, "that's": {},
}

// subjectIsEntityShaped reports whether a candidate subject looks like a graph
// entity rather than a sentence fragment chopped out of response prose. It
// rejects subjects that open with a pronoun/contraction/clause word (the
// fragment debris signature) — see extractKnowledgeFacts.
func subjectIsEntityShaped(subject string) bool {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return false
	}
	// A real graph entity in this codebase is a proper noun / capitalized term
	// ("Billing Service", "SQLite", "Roboticus"). A subject whose first letter is
	// lowercase is prose chopped mid-sentence ("two data structures", "the ghola
	// tool ..."), not an entity.
	if r := []rune(subject)[0]; r >= 'a' && r <= 'z' {
		return false
	}
	first := subject
	if i := strings.IndexByte(first, ' '); i >= 0 {
		first = first[:i]
	}
	if _, bad := fragmentSubjectStarters[strings.ToLower(first)]; bad {
		return false
	}
	return true
}

func knowledgeFactID(sourceTable, sourceID, subject, relation, object string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(sourceTable + "|" + sourceID + "|" + strings.ToLower(subject) + "|" + relation + "|" + strings.ToLower(object)))
	return fmt.Sprintf("fact_%08x", h.Sum32())
}

// Turn classification and tool output helpers moved to manager_classify.go.\n\n

// autoIndex creates a memory_index entry for a newly stored memory.
// Rust parity: auto_index() is called after every store_* function during ingestion.
// Uses INSERT OR IGNORE so consolidation backfill won't create duplicates.
func (mm *Manager) autoIndex(ctx context.Context, sourceTable, sourceID, content string) {
	summary := content
	if len(summary) > 200 {
		summary = summary[:200]
	}
	_, err := mm.store.ExecContext(ctx,
		`INSERT OR IGNORE INTO memory_index (id, source_table, source_id, summary)
		 VALUES (?, ?, ?, ?)`,
		db.NewID(), sourceTable, sourceID, summary)
	if err != nil {
		log.Debug().Err(err).Str("source", sourceTable).Msg("auto-index: insert failed")
	}
}
