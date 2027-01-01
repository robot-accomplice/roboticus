// Code organization: part of package memory, split from manager.go (~500-line cap).
package memory

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
	"roboticus/internal/redact"
	"roboticus/internal/textutil"

	"github.com/rs/zerolog/log"
)

// storeEpisodicMemoryMarked writes an episodic row and, when untrustedSource is set, marks it as
// made from outside-author text in the same transaction (KOP-311). Consolidation reads the mark.
// The entry and its memory_index row go in one transaction too (KOP-435): an entry without its
// index row is invisible to retrieval. The embedding is a network call, so it runs after the
// commit; a miss there is backfilled later.
func operatingAgeArg(ctx context.Context, store *db.Store) any {
	if sec := db.OperatingTimeSeconds(ctx, store); sec > 0 {
		return sec
	}
	return nil
}

func (mm *Manager) storeEpisodicMemoryMarked(ctx context.Context, classification, content string, importance int, untrustedSource string) {
	entryID := db.NewID()
	opSec := operatingAgeArg(ctx, mm.store)
	if err := mm.store.InTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance, operating_age_sec)
			 VALUES (?, ?, ?, ?, ?)`,
			entryID, classification, content, importance, opSec,
		); err != nil {
			return err
		}
		if untrustedSource != "" {
			if err := markEpisodicUntrusted(ctx, tx, entryID, untrustedSource); err != nil {
				return err
			}
		}
		return autoIndex(ctx, tx, "episodic_memory", entryID, content)
	}); err != nil {
		log.Warn().Err(err).Msg("failed to store episodic memory")
		return
	}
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
//
// The provenance argument is REQUIRED, not optional. Every caller has to say where the content came
// from, so a new write path into permanent, cross-session memory cannot inherit "asserted" by
// forgetting a field (KOP-109 (#343)).
func (mm *Manager) storeSemanticMemory(ctx context.Context, category, key, value string, provenance Provenance) {
	if err := mm.writeSemanticMemory(ctx, category, key, value, provenance); err != nil {
		log.Warn().Err(err).Msg("failed to store semantic memory")
	}
}

// writeSemanticMemory is storeSemanticMemory with the error returned, for a caller that must know
// the write landed: an operator approval from the review queue (KOP-311) is recorded only after it.
func (mm *Manager) writeSemanticMemory(ctx context.Context, category, key, value string, provenance Provenance) error {
	// Semantic memory is PERMANENT and is surfaced into future sessions indefinitely, which makes it
	// the worst place for a credential to land. Callers hand it session content, turn summaries and
	// distilled pad bodies -- all of which can carry a token the agent read off a page -- so the
	// scrub belongs at this one sink rather than at each of them. Identity is left intact: the
	// operator's own facts are what this table is FOR.
	if safe, found := redact.Credentials(value); len(found) > 0 {
		log.Warn().Str("category", category).Strs("kinds", found).
			Msg("semantic memory: credentials scrubbed before permanent write")
		value = safe
	}
	// The upsert, its index row and its knowledge facts go in one transaction
	// (KOP-435). The embedding runs after the commit, as in the episodic path.
	entryID := db.NewID()
	actualID := entryID
	opSec := operatingAgeArg(ctx, mm.store)
	if err := mm.store.InTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value, provenance, version, effective_date, operating_age_sec)
		 VALUES (?, ?, ?, ?, ?, 1, datetime('now'), ?)
		 ON CONFLICT(category, key) DO UPDATE SET
		     value = excluded.value,
		     provenance = excluded.provenance,
		     updated_at = datetime('now'),
		     operating_age_sec = excluded.operating_age_sec,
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
			entryID, category, key, value, string(provenance), opSec,
		); err != nil {
			return err
		}
		// On conflict the row keeps its old id; index and facts must point at it.
		if err := tx.QueryRowContext(ctx,
			`SELECT id FROM semantic_memory WHERE category = ? AND key = ?`,
			category, key,
		).Scan(&actualID); err != nil {
			return fmt.Errorf("read back semantic id: %w", err)
		}
		if err := autoIndex(ctx, tx, "semantic_memory", actualID, key+": "+value); err != nil {
			return err
		}
		return storeKnowledgeFacts(ctx, tx, "semantic_memory", actualID, key, value)
	}); err != nil {
		return err
	}
	mm.embedAndStore(ctx, "semantic_memory", actualID, key+": "+value)
	return nil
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

// storeProceduralMemory writes a distilled procedure, scrubbing credentials AT THE SINK.
//
// It exists as a named sink rather than an inline INSERT because of what the inline one did: the
// lesson branch of routeFinding wrote model-derived key and value straight into procedural_memory
// with no redaction, while its sibling fact branch was covered because it happened to route through
// storeSemanticMemory. Both distil the same untrusted pad body; only one was protected, and the
// enumeration gate could not see the difference, because it enumerates callers of NAMED SINKS and a
// bare ExecContext is not one. Giving this crossing a name is what puts it back inside the gate.
//
// procedural_memory is read back into the model's context (memory_recall, memory_search, the
// procedural retrieval tier), so an unredacted write here is a permanent, model-readable one.
func (mm *Manager) storeProceduralMemory(ctx context.Context, name, steps string, provenance Provenance) error {
	if safe, found := redact.Credentials(name); len(found) > 0 {
		log.Warn().Strs("kinds", found).
			Msg("procedural memory: credentials scrubbed from name before permanent write")
		name = safe
	}
	if safe, found := redact.Credentials(steps); len(found) > 0 {
		log.Warn().Strs("kinds", found).
			Msg("procedural memory: credentials scrubbed from steps before permanent write")
		steps = safe
	}
	_, err := mm.store.ExecContext(ctx,
		`INSERT INTO procedural_memory (id, name, steps, provenance)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET steps = excluded.steps, provenance = excluded.provenance, updated_at = datetime('now')`,
		db.NewID(), name, steps, string(provenance),
	)
	return err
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
			mm.errBus.ReportIfErr(err, "memory", "record_tool_success", errbus.SevWarning)
		}
	} else {
		if _, err := mm.store.ExecContext(ctx,
			`INSERT INTO procedural_memory (id, name, steps, failure_count)
			 VALUES (?, ?, '', 1)
			 ON CONFLICT(name) DO UPDATE SET failure_count = failure_count + 1, updated_at = datetime('now')`,
			db.NewID(), toolName,
		); err != nil {
			mm.errBus.ReportIfErr(err, "memory", "record_tool_failure", errbus.SevWarning)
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
				mm.errBus.ReportIfErr(err, "memory", "ingest_relationship", errbus.SevWarning)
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
		prefix = textutil.TruncateBytes(prefix, 60)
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

// storeKnowledgeFacts writes the facts in value and their index rows through q,
// which is the caller's transaction (KOP-435). It stops at the first failure so
// the caller rolls the whole memory write back.
func storeKnowledgeFacts(ctx context.Context, q db.Querier, sourceTable, sourceID, key, value string) error {
	for _, fact := range extractKnowledgeFacts(key, value) {
		factID := knowledgeFactID(sourceTable, sourceID, fact.Subject, fact.Relation, fact.Object)
		if _, err := q.ExecContext(ctx,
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
			return fmt.Errorf("store knowledge fact: %w", err)
		}
		if err := autoIndex(ctx, q, "knowledge_facts", factID, fact.Subject+" "+fact.Relation+" "+fact.Object); err != nil {
			return err
		}
	}
	return nil
}

func extractKnowledgeFacts(key, value string) []extractedFact {
	text := strings.TrimSpace(value)
	if text == "" {
		return nil
	}

	subjectHint := strings.TrimSpace(key)
	seen := make(map[string]struct{})
	var facts []extractedFact

	// A relation lives inside one sentence. Splitting the whole text at the first marker made the
	// subject everything before it and the object everything after it: a 3,844-char reply became one
	// 3,839-char "relation" that was then stored in the episode summary (RCA 2026-12-09).
	for _, sentence := range textutil.Sentences(text) {
		facts = appendSentenceFacts(facts, seen, subjectHint, sentence)
	}
	return facts
}

// appendSentenceFacts adds the relations of one sentence that pass the subject rules.
func appendSentenceFacts(facts []extractedFact, seen map[string]struct{}, subjectHint, text string) []extractedFact {
	lower := strings.ToLower(text)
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

// subjectIsEntityShaped reports whether a candidate subject looks like a graph
// entity rather than a sentence fragment chopped out of response prose. It
// delegates to db.EntityShapedSubject so per-document extraction here and the
// distilled-relation write gate (db.MemoryRepository.StoreKnowledgeFact) enforce
// one authoritative rule — see extractKnowledgeFacts.
func subjectIsEntityShaped(subject string) bool {
	return db.EntityShapedSubject(subject)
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
// It writes through q, the caller's transaction, and returns the error so the
// memory row it indexes rolls back with it (KOP-435).
func autoIndex(ctx context.Context, q db.Querier, sourceTable, sourceID, content string) error {
	summary := content
	if len(summary) > 200 {
		summary = textutil.TruncateBytes(summary, 200)
	}
	if _, err := q.ExecContext(ctx,
		`INSERT OR IGNORE INTO memory_index (id, source_table, source_id, summary)
		 VALUES (?, ?, ?, ?)`,
		db.NewID(), sourceTable, sourceID, summary); err != nil {
		return fmt.Errorf("auto-index %s: %w", sourceTable, err)
	}
	return nil
}
