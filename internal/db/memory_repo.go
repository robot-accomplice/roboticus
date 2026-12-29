package db

import (
	"context"
	"fmt"
	"strings"
)

// CanonicalGraphRelations is the authoritative set of relations that may be
// written to knowledge_facts. Retrieval's KnowledgeGraph treats these (and
// only these) as traversable dependency edges, so the write gate enforces
// the same set to prevent non-traversable relations from sneaking in and
// silently excluding themselves from path / impact queries.
//
// To introduce a new relation:
//  1. Add it here.
//  2. Update the extractor in
//     internal/agent/memory/manager.go::graphRelationPatterns so the
//     ingestion pipeline produces the new relation on matching text.
//  3. Update internal/agent/memory/graph.go::IsTraversableRelation (a test
//     enforces parity between this list and IsTraversableRelation).
var CanonicalGraphRelations = []string{
	"depends_on", "uses", "blocked_by", "blocks",
	"causes", "caused_by", "version_of", "owned_by",
}

// IsCanonicalGraphRelation reports whether relation is in the canonical set.
func IsCanonicalGraphRelation(relation string) bool {
	for _, r := range CanonicalGraphRelations {
		if r == relation {
			return true
		}
	}
	return false
}

// fragmentSubjectStarters are sentence-fragment / prose openers that mark a
// would-be knowledge_fact subject as response prose rather than a graph entity.
// Lowercase; matched against the lowercased first word of the candidate subject.
// This is the single source of truth: the memory-package extractor's
// subjectIsEntityShaped delegates here so per-document extraction and distilled
// promotion share one rule.
var fragmentSubjectStarters = map[string]struct{}{
	"i": {}, "i'll": {}, "i'd": {}, "i'm": {}, "i've": {},
	"we": {}, "we'll": {}, "we'd": {}, "we're": {}, "we've": {},
	"you": {}, "you'll": {}, "you'd": {}, "you're": {}, "you've": {},
	"they": {}, "it": {}, "he": {}, "she": {},
	"to": {}, "and": {}, "but": {}, "so": {}, "then": {}, "if": {}, "because": {},
	"let's": {}, "here's": {}, "there's": {}, "that's": {},
}

// EntityShapedSubject reports whether a candidate knowledge_fact subject looks
// like a graph entity (a proper noun / capitalized term) rather than a sentence
// fragment chopped out of response prose. It rejects an empty subject, one whose
// first letter is ASCII-lowercase ("two data structures"), or one opening with a
// pronoun/contraction/clause word ("I'll", "To design ..."). This is the strict
// rule used by the per-document extractor, where a lowercase first letter
// reliably signals mid-sentence prose.
func EntityShapedSubject(subject string) bool {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return false
	}
	if r := []rune(subject)[0]; r >= 'a' && r <= 'z' {
		return false
	}
	return !SubjectOpensWithFragmentWord(subject)
}

// SubjectOpensWithFragmentWord reports whether a subject opens with a
// pronoun/contraction/clause word ("I'll", "To design ...") — the unambiguous
// prose-fragment signature. It does NOT apply the lowercase-first-letter
// heuristic, so it is the right gate for the distilled-relation write path
// (StoreKnowledgeFact), where a multi-word lowercase concept ("rollout
// controller") is a legitimate entity rather than chopped prose. Returns false
// for an empty subject (an empty subject is rejected separately by the caller).
func SubjectOpensWithFragmentWord(subject string) bool {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return false
	}
	first := subject
	if i := strings.IndexByte(first, ' '); i >= 0 {
		first = first[:i]
	}
	_, bad := fragmentSubjectStarters[strings.ToLower(first)]
	return bad
}

// MemoryRepository handles persisted memory-store writes.
type MemoryRepository struct {
	q Querier
}

// NewMemoryRepository creates a memory repository.
func NewMemoryRepository(q Querier) *MemoryRepository {
	return &MemoryRepository{q: q}
}

// RecallReinforcement is the confidence increment a durable (semantic) memory earns
// each time it is recalled. Chosen well above one 0.995/day decay step so a single
// recall offsets many days of decay, making retention usefulness-driven rather than
// timer-driven while still letting never-recalled memory age out.
const RecallReinforcement = 0.05

// MarkContacted bumps last_contacted_at = now for the given memory rows in table
// (episodic_memory or semantic_memory), recording a recall/reinforcement "contact". This is what
// lets recalled or reinforced memory keep its place: the cold-demotion (repairColdMemory) only
// demotes memory whose last contact is older than the cold window, so a contacted memory's clock
// is reset here and it never ages out. Set-based single UPDATE (brief writer lock, contention
// discipline); a no-op on empty ids. table is a fixed internal value guarded to the known memory
// tables, and ids are parameterized.
// contactTables are the memory tables with a last_contacted_at column: recall resets their
// cold-demotion clock (MarkContacted).
var contactTables = map[string]bool{tableEpisodicMemory: true, tableSemanticMemory: true}

// TracksContact reports whether recall records contact on rows of table.
func TracksContact(table string) bool { return contactTables[table] }

func (r *MemoryRepository) MarkContacted(ctx context.Context, table string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if !TracksContact(table) {
		return fmt.Errorf("MarkContacted: unsupported memory table %q", table)
	}
	ph := make([]byte, 0, len(ids)*2)
	args := make([]any, len(ids))
	for i, id := range ids {
		if i > 0 {
			ph = append(ph, ',')
		}
		ph = append(ph, '?')
		args[i] = id
	}
	// Reinforce on recall: recalling a durable (semantic) memory earns it confidence,
	// so usefulness — not a blind decay timer — keeps it above the 0.15 prune line.
	// This reverses the exclude->never-contacted->decay->prune starvation now that
	// durable memory is a first-class recall candidate. Capped at 1.0; a single recall
	// bump (RecallReinforcement) far exceeds one decay step, so used memory survives
	// while never-recalled memory still ages out (retention-by-usefulness preserved).
	setClause := "last_contacted_at = datetime('now')"
	if table == tableSemanticMemory {
		setClause += fmt.Sprintf(", confidence = MIN(1.0, confidence + %g)", RecallReinforcement)
	}
	_, err := r.q.ExecContext(ctx,
		"UPDATE "+table+" SET "+setClause+" WHERE id IN ("+string(ph)+")", args...)
	return err
}

// StoreSemantic upserts a semantic-memory fact.
func (r *MemoryRepository) StoreSemantic(ctx context.Context, id, category, key, value string, confidence float64) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(category, key) DO UPDATE SET value = excluded.value, confidence = excluded.confidence,
		 memory_state = 'active', state_reason = NULL`,
		id, category, key, value, confidence)
	return err
}

// StoreKnowledgeFact upserts a typed graph fact. The relation is validated
// against CanonicalGraphRelations and the subject is rejected when empty or when
// it opens with a prose-fragment word, so retrieval-layer path and impact
// traversals can trust every row they read. This is the shared write gate for
// distilled-relation promotion
// (consolidation_distillation.promoteDistilledRelations). It uses the
// fragment-opener signal rather than the per-document extractor's stricter
// lowercase-first-letter rule, because distilled triples legitimately carry
// multi-word lowercase concept subjects ("rollout controller"); the lowercase
// heuristic is a per-document false-positive guard, not a distillation rule.
func (r *MemoryRepository) StoreKnowledgeFact(ctx context.Context, id, subject, relation, object, sourceTable, sourceID string, confidence float64) error {
	if !IsCanonicalGraphRelation(relation) {
		return fmt.Errorf("knowledge_facts: relation %q is not canonical; allowed set: %v", relation, CanonicalGraphRelations)
	}
	if strings.TrimSpace(subject) == "" || SubjectOpensWithFragmentWord(subject) {
		return fmt.Errorf("knowledge_facts: subject %q is not entity-shaped (empty or prose-fragment opener)", subject)
	}
	_, err := r.q.ExecContext(ctx,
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
		id, subject, relation, object, sourceTable, sourceID, confidence)
	return err
}
