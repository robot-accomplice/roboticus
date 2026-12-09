// Code organization: part of package memory, split from consolidation_phases.go (~500-line cap).
package memory

import (
	"context"
	"database/sql"
	"fmt"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"

	"github.com/rs/zerolog/log"
)

// episodicPromotion promotes groups of similar episodes into semantic rows. It returns the groups
// promoted and the scope rows copied onto the new semantic rows. A group forms only among episodes
// with the same scope set (see consolidation_scope.go), so a promoted row never carries one
// principal's text under another principal's scope.
func (p *ConsolidationPipeline) episodicPromotion(ctx context.Context, store *db.Store) (int, int) {
	rows, err := store.QueryContext(ctx,
		`SELECT id, content, classification FROM episodic_memory
		 WHERE memory_state = 'active'
		   AND content NOT LIKE '%Outcome: partial%'
		   AND content NOT LIKE '%Outcome: failure%'
		   AND content NOT LIKE '%GuardViolations:%'`)
	if err != nil {
		return 0, 0
	}
	defer func() { _ = rows.Close() }()

	type epEntry struct {
		id             string
		content        string
		classification string
	}
	var entries []epEntry
	for rows.Next() {
		var e epEntry
		if rows.Scan(&e.id, &e.content, &e.classification) == nil {
			entries = append(entries, e)
		}
	}
	_ = rows.Close()

	// Scope sets decide who may group. Promotion makes a new row from the group, so a lookup
	// failure promotes nothing: guessing "unscoped" could move a principal's text into a row
	// that everyone can read.
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.id
	}
	scopeSets, serr := scopeSetsFor(ctx, store, episodicLayer, ids)
	if serr != nil {
		log.Warn().Err(serr).Msg("consolidation: promotion skipped, scope sets unreadable")
		return 0, 0
	}
	// Fail closed like the scope lookup: a row whose mark cannot be read might be outside-author text.
	untrusted, uerr := episodicUntrustedSources(ctx, store, ids)
	if uerr != nil {
		log.Warn().Err(uerr).Msg("consolidation: promotion skipped, untrusted marks unreadable")
		return 0, 0
	}

	// Find groups of 3+ similar entries (Jaccard > PromotionGroupThreshold) with the same scope set.
	promoted, scopesCopied := 0, 0
	largestGroup := 0
	used := make(map[int]bool)
	for i := 0; i < len(entries); i++ {
		if used[i] {
			continue
		}
		group := []int{i}
		for j := i + 1; j < len(entries); j++ {
			if used[j] || db.ScopeKey(scopeSets[entries[i].id]) != db.ScopeKey(scopeSets[entries[j].id]) {
				continue
			}
			if jaccardSimilarity(entries[i].content, entries[j].content) > PromotionGroupThreshold {
				group = append(group, j)
			}
		}
		largestGroup = max(largestGroup, len(group))
		if len(group) < minPromotionGroup {
			continue
		}
		// Mark all members as used.
		for _, idx := range group {
			used[idx] = true
		}

		// Pick the longest entry content as the representative.
		best := entries[group[0]]
		for _, idx := range group[1:] {
			if len(entries[idx].content) > len(best.content) {
				best = entries[idx]
			}
		}

		// Determine the semantic value: LLM-distilled fact or raw longest entry.
		maxDistill := p.MaxDistillPerRun
		if maxDistill <= 0 {
			maxDistill = 5
		}
		semanticValue := best.content
		if p.Distiller != nil && promoted < maxDistill {
			groupTexts := make([]string, len(group))
			for gi, idx := range group {
				groupTexts[gi] = entries[idx].content
			}
			if distilled, err := p.Distiller.Distill(ctx, groupTexts); err == nil && distilled != "" {
				semanticValue = distilled
			} else if err != nil {
				log.Debug().Err(err).Msg("consolidation: LLM distillation failed, using longest entry")
			}
		}

		// Create semantic entry. The key MUST carry a content hash (semanticKey, the
		// same convention the ingestion path uses) — a bare content prefix collides
		// two distinct facts that share their first chars onto one (category,key), and
		// the upsert must write value=excluded.value, or the colliding fact's value is
		// silently discarded (load-bearing semantic-fact loss during consolidation).
		// The key also carries the scope set, and the new row gets the sources' scopes in the same
		// transaction (consolidation_scope.go).
		groupScopes := scopeSets[best.id]
		key := scopedSemanticKey(best.content, groupScopes)
		stateReason := "consolidated to semantic"
		source := ""
		for _, idx := range group {
			if src := untrusted[entries[idx].id]; src != "" {
				source = src
				break
			}
		}
		if source != "" {
			// A member was made from outside-author text (KOP-311): hold the promotion for the
			// operator. The members are still marked promoted, so the next run does not hold the
			// same group again.
			holdCandidate(ctx, store, ReviewCandidate{Layer: ReviewLayerSemantic, Origin: ReviewOriginConsolidation,
				Category: best.classification, Key: key, Value: semanticValue, Provenance: ProvenanceDistilled,
				Scopes: groupScopes, UntrustedSource: source})
			stateReason = "held for review"
		} else {
			copied, err := upsertPromotedSemantic(ctx, store, best.classification, key, semanticValue, groupScopes)
			if err != nil {
				log.Warn().Err(err).Msg("consolidation: promotion insert failed")
				continue
			}
			scopesCopied += copied
		}

		// Mark episodic entries as promoted.
		for _, idx := range group {
			if _, err := store.ExecContext(ctx,
				`UPDATE episodic_memory SET memory_state = 'promoted', state_reason = ?
				 WHERE id = ?`, stateReason, entries[idx].id); err != nil {
				log.Warn().Err(err).Str("id", entries[idx].id).Msg("consolidation: failed to mark episodic as promoted")
			}
		}
		promoted++
	}
	if promoted == 0 {
		notePhase(ctx, phaseEpisodicPromotionName, len(entries), fmt.Sprintf("no group of %d or more similar episodes (largest group %d)", minPromotionGroup, largestGroup))
	} else {
		notePhase(ctx, phaseEpisodicPromotionName, len(entries), "")
	}
	return promoted, scopesCopied
}

// phaseContradictionDetection finds semantic entries that contradict others
// in the same category (based on embedding cosine similarity + subject overlap).
// When two entries share a subject but differ in predicate, the older one is
// marked superseded. This prevents the agent from holding mutually exclusive
// beliefs simultaneously.
//
// Scope: checks ALL active semantic entries per category (not just new ones),
// because rephrased entries from different sessions may both predate the last
// consolidation cutoff. Bounded by LIMIT 50 per category scan.
func (p *ConsolidationPipeline) phaseContradictionDetection(ctx context.Context, store *db.Store) int {
	if p.EmbedClient == nil || store == nil {
		return 0
	}

	// Get all active semantic entries, ordered newest first.
	// We compare each entry against all others in the same category.
	rows, err := store.QueryContext(ctx,
		`SELECT id, category, key, value FROM semantic_memory
		 WHERE memory_state = 'active'
		 ORDER BY updated_at DESC LIMIT 50`)
	if err != nil {
		return 0
	}
	defer func() { _ = rows.Close() }()

	type semEntry struct {
		id, category, key, value string
	}
	var activeEntries []semEntry
	for rows.Next() {
		var e semEntry
		if rows.Scan(&e.id, &e.category, &e.key, &e.value) == nil {
			activeEntries = append(activeEntries, e)
		}
	}
	_ = rows.Close()

	if len(activeEntries) == 0 {
		return 0
	}

	superseded := 0
	alreadySuperseded := make(map[string]bool) // Track IDs superseded in this run.
	for _, entry := range activeEntries {
		if alreadySuperseded[entry.id] {
			continue // This entry was already superseded by a newer one — skip.
		}
		newVec, err := p.EmbedClient.EmbedSingle(ctx, entry.value, llm.TaskClustering)
		if err != nil || len(newVec) == 0 {
			continue
		}

		// Find other active entries in the same category.
		existRows, err := store.QueryContext(ctx,
			`SELECT id, value FROM semantic_memory
			 WHERE memory_state = 'active' AND category = ? AND id != ?
			 ORDER BY updated_at DESC LIMIT 20`,
			entry.category, entry.id)
		if err != nil {
			continue
		}

		for existRows.Next() {
			var existID, existValue string
			if existRows.Scan(&existID, &existValue) != nil {
				continue
			}
			// Skip if values are identical (not a contradiction, just a duplicate).
			if existValue == entry.value {
				continue
			}
			existVec, err := p.EmbedClient.EmbedSingle(ctx, existValue, llm.TaskClustering)
			if err != nil || len(existVec) == 0 {
				continue
			}
			// This 0.7 cosine cutoff predates the nomic-task-v1 prefix + ollama
			// 0.30.6 pin. Both sides embed with the same task (TaskClustering) so
			// the comparison is internally consistent, but the absolute cutoff is
			// not yet anchored to that baseline. Roadmap item
			// contradiction-detection-soak-calibration tracks re-deriving it.
			sim := llm.CosineSimilarity(newVec, existVec)
			if sim > 0.7 {
				// High similarity + different content → check if same subject (contradiction)
				// vs different subject (complementary). Same-subject entries that differ
				// in predicate are contradictions; different-subject entries are complementary.
				if subjectSimilarity(entry.value, existValue) > 0.5 {
					if _, err := store.ExecContext(ctx,
						`UPDATE semantic_memory
						    SET memory_state = 'stale',
						        state_reason = 'superseded by newer entry',
						        superseded_by = ?
						  WHERE id = ?`, entry.id, existID); err == nil {
						alreadySuperseded[existID] = true
						superseded++
					}
				}
				// Different subjects → complementary facts → leave both active.
			}
		}
		_ = existRows.Close()
	}
	return superseded
}

// Phase 4: Exponential confidence decay on semantic entries not recently accessed.
func (p *ConsolidationPipeline) phaseConfidenceDecay(ctx context.Context, store *db.Store) int {
	// The floor is per category now, so there is no SQL prefilter on confidence: a category may
	// have a floor below the global one. The newConf < confidence check below skips rows already
	// at their floor.
	ret := core.DefaultMemoryRetention()
	if p.Retention != nil {
		ret = *p.Retention
	}
	overrides := map[string]core.MemoryRetentionOverride{}
	for _, o := range ret.OverridesForTier(core.MemoryTierSemantic.String()) {
		overrides[o.Category] = o
	}
	decayFor := func(category string) (factor, floor float64) {
		if o, ok := overrides[category]; ok {
			return ret.EffectiveDecay(o)
		}
		return ret.DecayFactor, ret.DecayFloor
	}
	rows, err := store.QueryContext(ctx,
		`SELECT id, category, confidence, julianday('now') - julianday(updated_at) as days_stale
		 FROM semantic_memory
		 WHERE memory_state = 'active'`)
	if err != nil {
		return 0
	}
	defer func() { _ = rows.Close() }()

	type decayEntry struct {
		id            string
		newConfidence float64
	}
	var updates []decayEntry
	for rows.Next() {
		var id string
		var category sql.NullString
		var confidence, daysStale float64
		if rows.Scan(&id, &category, &confidence, &daysStale) != nil {
			continue
		}
		if daysStale < 1 {
			continue
		}
		// Rust parity: constant multiplier 0.995 applied once per 24h sentinel gate,
		// not exponential per-day decay. Each consolidation pass applies one decay step
		// for entries that haven't been updated in >= 24h.
		factor, floor := decayFor(category.String)
		newConf := confidence * factor
		if newConf < floor {
			newConf = floor
		}
		if newConf < confidence {
			updates = append(updates, decayEntry{id: id, newConfidence: newConf})
		}
	}
	_ = rows.Close()

	for _, u := range updates {
		if _, err := store.ExecContext(ctx,
			`UPDATE semantic_memory SET confidence = ? WHERE id = ?`, u.newConfidence, u.id); err != nil {
			log.Warn().Err(err).Str("id", u.id).Msg("consolidation: confidence decay write failed")
		}
	}
	return len(updates)
}

// Phase 5: Importance decay on episodic entries older than 7 days.
func (p *ConsolidationPipeline) phaseImportanceDecay(ctx context.Context, store *db.Store) int {
	rows, err := store.QueryContext(ctx,
		`SELECT id, importance, julianday('now') - julianday(created_at) as age_days
		 FROM episodic_memory
		 WHERE memory_state = 'active' AND importance > 1`)
	if err != nil {
		return 0
	}
	defer func() { _ = rows.Close() }()

	type decayEntry struct {
		id            string
		newImportance int
	}
	var updates []decayEntry
	for rows.Next() {
		var id string
		var importance int
		var ageDays float64
		if rows.Scan(&id, &importance, &ageDays) != nil {
			continue
		}
		if ageDays <= 7 {
			continue
		}
		weeksOld := int((ageDays - 7) / 7)
		if weeksOld < 1 {
			weeksOld = 1
		}
		newImp := importance - weeksOld
		if newImp < 1 {
			newImp = 1
		}
		if newImp < importance {
			updates = append(updates, decayEntry{id: id, newImportance: newImp})
		}
	}
	_ = rows.Close()

	for _, u := range updates {
		if _, err := store.ExecContext(ctx,
			`UPDATE episodic_memory SET importance = ? WHERE id = ?`, u.newImportance, u.id); err != nil {
			log.Warn().Err(err).Str("id", u.id).Msg("consolidation: importance decay write failed")
		}
	}
	return len(updates)
}

// Phase 6: Pruning — mark entries for pruning based on thresholds.
func (p *ConsolidationPipeline) phasePruning(ctx context.Context, store *db.Store) int {
	pruned := 0

	// Prune semantic entries with confidence < 0.15.
	res, err := store.ExecContext(ctx,
		`UPDATE semantic_memory SET memory_state = 'pruned', state_reason = 'low confidence'
		 WHERE memory_state = 'active' AND confidence < 0.15`)
	if err == nil {
		n, _ := res.RowsAffected()
		pruned += int(n)
	}

	// Prune episodic entries with importance <= 1 AND age > 30 days.
	res, err = store.ExecContext(ctx,
		`UPDATE episodic_memory SET memory_state = 'pruned', state_reason = 'low importance and old'
		 WHERE memory_state = 'active' AND importance <= 1
		 AND julianday('now') - julianday(created_at) > 30`)
	if err == nil {
		n, _ := res.RowsAffected()
		pruned += int(n)
	}

	return pruned
}

// Phase 7: Orphan cleanup: delete orphaned embeddings, index entries, and FTS rows. The scope sweep
// that follows it lives in consolidation_scope.go (orphanCleanup).
func (p *ConsolidationPipeline) orphanCleanupRows(ctx context.Context, store *db.Store) int {
	total := 0

	// 7a: Orphaned embeddings — source_id not in any memory table.
	// Migration 039 normalized all legacy short names; only full names remain.
	res, err := store.ExecContext(ctx,
		`DELETE FROM embeddings WHERE
		 (source_table = 'episodic_memory' AND source_id NOT IN (SELECT id FROM episodic_memory)) OR
		 (source_table = 'semantic_memory' AND source_id NOT IN (SELECT id FROM semantic_memory)) OR
		 (source_table = 'procedural_memory' AND source_id NOT IN (SELECT id FROM procedural_memory)) OR
		 (source_table = 'relationship_memory' AND source_id NOT IN (SELECT id FROM relationship_memory)) OR
		 (source_table = 'knowledge_facts' AND source_id NOT IN (SELECT id FROM knowledge_facts)) OR
		 (source_table = 'working_memory' AND source_id NOT IN (SELECT id FROM working_memory))`)
	if err != nil {
		log.Warn().Err(err).Msg("consolidation: orphan embedding cleanup failed")
	} else {
		n, _ := res.RowsAffected()
		total += int(n)
	}

	// 7b: Orphaned index entries — source_id not in source table.
	res, err = store.ExecContext(ctx,
		`DELETE FROM memory_index WHERE
		 (source_table = 'episodic_memory' AND source_id NOT IN (SELECT id FROM episodic_memory)) OR
		 (source_table = 'semantic_memory' AND source_id NOT IN (SELECT id FROM semantic_memory)) OR
		 (source_table = 'procedural_memory' AND source_id NOT IN (SELECT id FROM procedural_memory)) OR
		 (source_table = 'relationship_memory' AND source_id NOT IN (SELECT id FROM relationship_memory)) OR
		 (source_table = 'knowledge_facts' AND source_id NOT IN (SELECT id FROM knowledge_facts))`)
	if err != nil {
		log.Warn().Err(err).Msg("consolidation: orphan index cleanup failed")
	} else {
		n, _ := res.RowsAffected()
		total += int(n)
	}

	// 7c: Orphaned FTS entries — source_id not in memory_index.
	res, err = store.ExecContext(ctx,
		`DELETE FROM memory_fts WHERE rowid IN (
			SELECT mf.rowid FROM memory_fts mf
			WHERE NOT EXISTS (SELECT 1 FROM memory_index mi
				WHERE mi.source_table = mf.source_table AND mi.source_id = mf.source_id)
		)`)
	if err != nil {
		// FTS table may not exist — this is expected on fresh DBs.
		log.Debug().Err(err).Msg("consolidation: orphan FTS cleanup skipped")
	} else {
		n, _ := res.RowsAffected()
		total += int(n)
	}

	// 7d: Inactive working memory — sessions that are archived/expired.
	//
	// Scratchpads are archived FIRST. This delete would otherwise destroy them, and a scratchpad
	// from a failed multi-stage run is the recorded state that failure would be root-caused from
	// (Rule 14): expiry is supposed to archive a pad as a forensic document, not erase it. Ordering
	// is the whole guarantee here, so the archive call cannot be moved below this statement.
	mm := &Manager{store: store}
	moved, aerr := mm.ArchiveExpiredScratchpads(ctx)
	if aerr != nil {
		// The archive did NOT complete, so the sweep below must not run: it deletes working_memory
		// for every archived/expired session, which would destroy precisely the pads that failed to
		// be preserved. Logging and proceeding inverts this module's core guarantee (expiry archives,
		// never deletes) exactly under the condition that triggers it -- write contention, which this
		// database treats as routine. Skipping the sweep costs one deferred cleanup; proceeding costs
		// the forensic record of a failed run, permanently.
		log.Warn().Err(aerr).Int("archived_before_failure", moved).
			Msg("consolidation: archiving expired scratchpads FAILED; skipping the inactive-working-memory sweep so live pads are not destroyed. Cleanup resumes next run.")
		return total + moved
	}
	if moved > 0 {
		log.Info().Int("pads", moved).Msg("consolidation: archived expired scratchpads as forensic records")
		total += moved
	}
	res, err = store.ExecContext(ctx,
		`DELETE FROM working_memory WHERE session_id IN (
			SELECT id FROM sessions WHERE status IN ('archived', 'expired')
		)`)
	if err != nil {
		log.Debug().Err(err).Msg("consolidation: inactive working memory cleanup failed")
	} else {
		n, _ := res.RowsAffected()
		total += int(n)
	}

	return total
}

// Phase0_MarkDerivableStale marks tool-output-derived memory entries as stale.
// Tool outputs from derivable tools (list_directory, get_wallet_balance, etc.)
// produce ephemeral facts that become stale quickly. This phase marks any
// episodic entries originating from derivable tools so they do not pollute
// retrieval with outdated facts.
