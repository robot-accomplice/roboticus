// consolidation_distillation.go implements Milestone 8's cross-tier promotion
// phase: parse enriched episode_summary entries, detect patterns that recur
// across multiple successful episodes, and promote them into semantic memory.
//
// Why a dedicated phase? The existing episodicPromotion (phase 3) uses Jaccard
// similarity over raw episodic content, which is good at clustering near-
// duplicate episodes but loses the structured signal AnalyzeEpisode now
// writes (Learnings, FixPatterns, EvidenceRefs, FailedHypotheses,
// ResultQuality).
// This phase reads those structured fields back out of storage and uses them
// directly so repeat successes turn into reusable semantic knowledge without
// waiting for the episode count to hit the Jaccard threshold.
//
// EvidenceRefs are not read (dreaming plan F3): they are the memory and tool results a turn
// retrieved, not what happened in it. Promoting them fed retrieved memory back in as learned facts.

package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
)

// MinDistillSupport is the minimum number of episodes a learning
// must appear in before it is promoted. Keeping this at
// 3 avoids anecdote hijacking — one episode is noise, two is a coincidence,
// three is a pattern.
const MinDistillSupport = 3

// MinFixPatternSupport is more permissive than learning support because fix
// patterns already carry a success-after-failure signal, so 2 occurrences
// are meaningful.
const MinFixPatternSupport = 2

// MinRelationDistillSupport is the threshold for promoting a recurring
// (subject, relation, object) triple into knowledge_facts via the M8
// relational distillation phase. The bar is intentionally stricter than
// MinFixPatternSupport (which is 2) and equal to MinDistillSupport (3):
// promoted relations participate in graph traversals (path / impact /
// dependency) and a wrong relation contaminates downstream queries far
// more visibly than a wrong free-text learning, so a coincidence between
// two episodes isn't enough.
const MinRelationDistillSupport = 3

// distilledRelationConfidenceCap is below the per-document extraction
// confidence (0.95) so a later canonical document or explicit assertion
// can still supersede a distilled relation without a special-case rule.
const distilledRelationConfidenceCap = 0.9

// distilledRelationSourceTable tags promoted relations as having come from
// episode distillation rather than per-document semantic ingestion. The
// canonical relation gate (db.IsCanonicalGraphRelation) applies to both
// paths uniformly; this label exists for provenance / debugging only.
const distilledRelationSourceTable = "episodic_distillation"

// distillationTallies accumulates the per-pattern observation counts and
// exemplars gathered from the episode_summary rows in one pass so the
// promotion phases can apply their support thresholds.
type distillationTallies struct {
	episodes               []episodeFields
	fixPatternCount        map[string]int
	learningCount          map[string]int
	outcomePatternCount    map[string]int
	outcomePatternExemplar map[string]EpisodeOutcomePattern
	// relationCount keys on the lowercased canonical signature
	// "subject|relation|object" so two episodes that mention the same
	// triple in different cases or whitespace count as one observation.
	relationCount map[string]int
	// relationExemplar preserves the original-cased triple for the first
	// episode that mentioned it so the promoted knowledge_facts row keeps
	// human-readable casing rather than the lowercased tally key.
	relationExemplar map[string]EpisodeRelation
}

// phaseEpisodeDistillation inspects recent episode_summary entries, extracts
// the enriched structured fields, and promotes recurring patterns into
// semantic_memory. The phase is idempotent: semantic_memory uses UPSERT on
// (category, key) so re-running never duplicates.
//
// An episode from a turn that read outside-author text is skipped (KOP-311). A distilled pattern
// counts several episodes, so it cannot be held for review as one candidate the way a
// consolidation group is. The clean episodes still count.
func (p *ConsolidationPipeline) phaseEpisodeDistillation(ctx context.Context, store *db.Store) int {
	if store == nil {
		return 0
	}

	rows, err := store.QueryContext(ctx,
		`SELECT content, COALESCE(content_json, '') FROM episodic_memory
		  WHERE classification = 'episode_summary'
		    AND memory_state = 'active'
		    AND id NOT IN (SELECT episodic_id FROM episodic_untrusted_source)
		  ORDER BY created_at DESC
		  LIMIT 200`)
	if err != nil {
		log.Debug().Err(err).Msg("consolidation: episode distillation load failed")
		return 0
	}
	defer func() { _ = rows.Close() }()

	t := tallyEpisodeDistillation(rows)
	p.retireEvidenceFacts(ctx, store)

	promoted := 0
	promoted += p.promoteDistilledStrings(ctx, store, t.learningCount, t.episodes, MinDistillSupport, "episode_learning", "episode_learning:", func(f episodeFields) []string { return f.Learnings })
	promoted += p.promoteDistilledStrings(ctx, store, t.fixPatternCount, t.episodes, MinFixPatternSupport, "fix_pattern", "fix_pattern:", func(f episodeFields) []string { return f.FixPatterns })
	promoted += p.promoteOutcomePatterns(ctx, store, t.outcomePatternCount, t.outcomePatternExemplar)

	relationsPromoted := p.promoteDistilledRelations(ctx, store, t.relationCount, t.relationExemplar)
	promoted += relationsPromoted

	if promoted > 0 {
		log.Info().
			Int("promoted", promoted).
			Int("learnings", len(t.learningCount)).
			Int("fix_patterns", len(t.fixPatternCount)).
			Int("relations_distilled", relationsPromoted).
			Int("episodes", len(t.episodes)).
			Str("category", "consolidation_distillation").
			Msg("consolidation: distilled patterns into semantic memory and knowledge_facts")
	}
	reason := ""
	if promoted == 0 {
		// The counts say which cause it is: too few episodes, no pattern that repeats, or
		// patterns that repeat but were already stored or filtered on the way in.
		reason = fmt.Sprintf("nothing promoted: patterns at or over support: learnings %d, fix patterns %d (outside-author episodes left out: %d)",
			countAtLeast(t.learningCount, MinDistillSupport), countAtLeast(t.fixPatternCount, MinFixPatternSupport),
			untrustedEpisodeSummaries(ctx, store))
	}
	notePhase(ctx, phaseEpisodeDistillationName, len(t.episodes), reason)
	return promoted
}

func countAtLeast(counts map[string]int, n int) int {
	k := 0
	for _, c := range counts {
		if c >= n {
			k++
		}
	}
	return k
}

// untrustedEpisodeSummaries counts the active episode summaries distillation leaves out because
// they were made from outside-author text. -1 when the count cannot be read.
func untrustedEpisodeSummaries(ctx context.Context, store *db.Store) int {
	n, err := db.NewMemoryReviewRepository(store).CountUntrustedEpisodeSummaries(ctx)
	if err != nil {
		return -1
	}
	return n
}

// tallyEpisodeDistillation scans the episode_summary rows and accumulates the
// per-pattern observation counts and exemplars used by the promotion phases.
func tallyEpisodeDistillation(rows *sql.Rows) distillationTallies {
	t := distillationTallies{
		fixPatternCount:        make(map[string]int),
		learningCount:          make(map[string]int),
		outcomePatternCount:    make(map[string]int),
		outcomePatternExemplar: make(map[string]EpisodeOutcomePattern),
		relationCount:          make(map[string]int),
		relationExemplar:       make(map[string]EpisodeRelation),
	}
	for rows.Next() {
		var content, contentJSON string
		if err := rows.Scan(&content, &contentJSON); err != nil {
			continue
		}
		fields := parseEpisodeSummaryStructured(content, contentJSON)
		t.episodes = append(t.episodes, fields)
		if fields.HighQuality {
			for _, learning := range fields.Learnings {
				key := strings.ToLower(strings.TrimSpace(learning))
				if key == "" {
					continue
				}
				t.learningCount[key]++
			}
			for _, pattern := range fields.FixPatterns {
				key := strings.ToLower(strings.TrimSpace(pattern))
				if key == "" {
					continue
				}
				t.fixPatternCount[key]++
			}
			// Tally relations once per episode; a single chatty episode that
			// mentions the same triple twice still counts as one observation
			// of that relation.
			seenInEpisode := make(map[string]struct{})
			for _, rel := range fields.Relations {
				subj := strings.TrimSpace(rel.Subject)
				relType := strings.TrimSpace(rel.Relation)
				obj := strings.TrimSpace(rel.Object)
				if subj == "" || relType == "" || obj == "" {
					continue
				}
				if !db.IsCanonicalGraphRelation(relType) {
					// Relation didn't pass the canonical gate (the per-document
					// extractor enforces this too, but defending in depth here
					// means a malformed episode_summary can't sneak a non-
					// canonical relation past the write step).
					continue
				}
				signature := strings.ToLower(subj) + "|" + relType + "|" + strings.ToLower(obj)
				if _, dup := seenInEpisode[signature]; dup {
					continue
				}
				seenInEpisode[signature] = struct{}{}
				t.relationCount[signature]++
				if _, ok := t.relationExemplar[signature]; !ok {
					t.relationExemplar[signature] = EpisodeRelation{
						Subject:  subj,
						Relation: relType,
						Object:   obj,
					}
				}
			}
		}
		for _, pat := range fields.OutcomePatterns {
			outcome := strings.ToLower(strings.TrimSpace(pat.Outcome))
			kind := strings.ToLower(strings.TrimSpace(pat.Kind))
			value := strings.ToLower(strings.TrimSpace(pat.Value))
			if outcome == "" || kind == "" || value == "" {
				continue
			}
			signature := outcome + "|" + kind + "|" + value
			t.outcomePatternCount[signature]++
			if _, ok := t.outcomePatternExemplar[signature]; !ok {
				t.outcomePatternExemplar[signature] = EpisodeOutcomePattern{
					Outcome: strings.TrimSpace(pat.Outcome),
					Kind:    strings.TrimSpace(pat.Kind),
					Value:   strings.TrimSpace(pat.Value),
				}
			}
		}
	}
	return t
}

// promoteDistilledStrings promotes free-text patterns (learnings, fix
// patterns) that recurred at least minSupport times into
// semantic_memory under the given category/key prefix. selector picks the
// matching slice from an episode for exemplar lookup.
func (p *ConsolidationPipeline) promoteDistilledStrings(ctx context.Context, store *db.Store, counts map[string]int, episodes []episodeFields, minSupport int, category, keyPrefix string, selector func(episodeFields) []string) int {
	promoted := 0
	for rawKey, count := range counts {
		if count < minSupport {
			continue
		}
		key := keyPrefix + shortHash(rawKey)
		value := firstMatchingPattern(episodes, rawKey, selector)
		if value == "" {
			continue
		}
		if p.upsertDistilledFact(ctx, store, category, key, value, count) {
			promoted++
		}
	}
	return promoted
}

// promoteOutcomePatterns promotes recurring procedural outcome patterns from
// structured episode summaries. This is the reuse-oriented surface for both
// positive and negative experience: repeated successes, failures, and mixed
// outcomes become queryable procedural knowledge instead of being flattened
// into only positive learnings or discarded as anecdotal failures.
func (p *ConsolidationPipeline) promoteOutcomePatterns(ctx context.Context, store *db.Store, counts map[string]int, exemplars map[string]EpisodeOutcomePattern) int {
	promoted := 0
	for signature, count := range counts {
		if count < MinDistillSupport {
			continue
		}
		exemplar, ok := exemplars[signature]
		if !ok {
			continue
		}
		key := "procedural_outcome:" + strings.ToLower(strings.TrimSpace(exemplar.Outcome)) + ":" +
			strings.ToLower(strings.TrimSpace(exemplar.Kind)) + ":" + shortHash(signature)
		value := formatProceduralOutcomePattern(exemplar)
		if p.upsertDistilledFact(ctx, store, "procedural_outcome", key, value, count) {
			promoted++
		}
	}
	return promoted
}

// promoteDistilledRelations performs M8 relational distillation: promote
// (subject, relation, object) triples that recurred across enough high-quality
// episodes to count as learned graph relations. Reuses the canonical-relation
// write gate via db.MemoryRepository.StoreKnowledgeFact, so the same vocabulary
// and validation rules apply to distilled and per-document extractions alike.
func (p *ConsolidationPipeline) promoteDistilledRelations(ctx context.Context, store *db.Store, counts map[string]int, exemplars map[string]EpisodeRelation) int {
	relationsPromoted := 0
	repo := db.NewMemoryRepository(store)
	for signature, count := range counts {
		if count < MinRelationDistillSupport {
			continue
		}
		exemplar, ok := exemplars[signature]
		if !ok {
			continue
		}
		factID := distilledRelationFactID(exemplar.Subject, exemplar.Relation, exemplar.Object)
		// Confidence scales with support but is capped below the
		// per-document extraction confidence so a later canonical
		// document can supersede a distilled relation without a
		// special-case rule.
		confidence := 0.5 + float64(count)*0.1
		if confidence > distilledRelationConfidenceCap {
			confidence = distilledRelationConfidenceCap
		}
		err := repo.StoreKnowledgeFact(ctx,
			factID,
			exemplar.Subject, exemplar.Relation, exemplar.Object,
			distilledRelationSourceTable, factID,
			confidence,
		)
		if err != nil {
			// Non-canonical relations are filtered above, so the only
			// expected errors here are transient store failures. Logged
			// at Debug because the next consolidation pass will retry.
			log.Debug().
				Err(err).
				Str("subject", exemplar.Subject).
				Str("relation", exemplar.Relation).
				Str("object", exemplar.Object).
				Msg("consolidation: distilled relation promotion failed")
			continue
		}
		relationsPromoted++
	}
	return relationsPromoted
}

// distilledRelationFactID is the stable knowledge_facts id used for a
// distilled triple. We hash on (subject, relation, object) only — not on a
// per-episode source id — so re-running consolidation upserts the same row
// rather than creating a new one each time. The "distill_" prefix
// distinguishes distilled rows from per-document extractions (which use
// the `fact_` prefix from manager.knowledgeFactID).
func distilledRelationFactID(subject, relation, object string) string {
	signature := strings.ToLower(subject) + "|" + relation + "|" + strings.ToLower(object)
	return "distill_" + shortHash(signature)
}

// upsertDistilledFact writes a distilled semantic fact. The confidence scales
// with support count but is capped at 0.95 — even repeated patterns benefit
// from a small uncertainty margin so they can still be superseded.
func (p *ConsolidationPipeline) upsertDistilledFact(ctx context.Context, store *db.Store, category, key, value string, support int) bool {
	confidence := 0.5 + float64(support)*0.1
	if confidence > 0.95 {
		confidence = 0.95
	}
	entryID := db.NewID()
	_, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(category, key) DO UPDATE SET
		     value = excluded.value,
		     confidence = MAX(semantic_memory.confidence, excluded.confidence),
		     memory_state = 'active',
		     state_reason = NULL,
		     updated_at = datetime('now')`,
		entryID, category, key, value, confidence,
	)
	if err != nil {
		log.Debug().Err(err).Str("category", category).Msg("consolidation: distilled fact upsert failed")
		return false
	}
	return true
}

// episodeFields is the parsed shape of an EpisodeSummary.FormatForStorage
// output. Keep the field list minimal — only what the distillation phase
// uses — so the parser can remain a plain string splitter.

// evidenceRetiredReason is the state_reason of a retired evidence fact.
const evidenceRetiredReason = "evidence ref: memory a turn retrieved, not experience (dreaming plan F3)"

// retireEvidenceFacts marks the learned_fact rows stale: distillation promoted them from evidence
// refs, which it no longer reads. They hold retrieved memory and tool statistics, which the stores
// they came from still hold.
func (p *ConsolidationPipeline) retireEvidenceFacts(ctx context.Context, store *db.Store) {
	n, err := db.NewFactRepository(store).RetireSemanticCategory(ctx, db.EvidenceFactCategory, evidenceRetiredReason)
	if err != nil {
		log.Warn().Err(err).Msg("consolidation: evidence fact retirement failed")
		return
	}
	if n > 0 {
		log.Info().Int("retired", n).Str("category", db.EvidenceFactCategory).Msg("consolidation: retired evidence facts")
	}
}
