// Code organization: part of package memory, split from consolidation_phases.go (~500-line cap).
package memory

import (
	"context"
	"database/sql"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"

	"github.com/rs/zerolog/log"
)

// phaseContradictionDetection finds semantic entries that contradict others
// in the same category (based on embedding cosine similarity + subject overlap).
// When two entries share a subject but differ in predicate, the older one is
// marked superseded. This prevents the agent from holding mutually exclusive
// beliefs simultaneously.
//
// Scope: checks ALL active semantic entries per category (not just new ones),
// because rephrased entries from different sessions may both predate the last
// consolidation cutoff. Bounded by LIMIT 50 per category scan.
type contradictionEntry struct {
	id, category, key, value string
}

type contradictionPeer struct {
	id, value string
}

func (p *ConsolidationPipeline) phaseContradictionDetection(ctx context.Context, store *db.Store) int {
	if p.EmbedClient == nil || store == nil {
		return 0
	}
	if p.turnBusy() {
		notePhase(ctx, "contradiction_detection", 0, "skipped: turn in flight")
		return 0
	}

	cur := p.curation()
	activeEntries := loadActiveSemanticEntries(ctx, store, cur.ContradictionScanLimit)
	if len(activeEntries) == 0 {
		return 0
	}

	// Memoize TaskClustering embeddings within this run so no value is embedded more than once.
	vecByValue := make(map[string][]float32, len(activeEntries))
	embedCached := func(val string) []float32 {
		if vec, ok := vecByValue[val]; ok {
			return vec
		}
		vec, err := p.EmbedClient.EmbedSingle(ctx, val, llm.TaskClustering)
		if err != nil || len(vec) == 0 {
			vecByValue[val] = nil
			return nil
		}
		vecByValue[val] = vec
		return vec
	}

	superseded := 0
	alreadySuperseded := make(map[string]bool)
	for _, entry := range activeEntries {
		if p.turnBusy() {
			break
		}
		if alreadySuperseded[entry.id] {
			continue
		}
		n, yielded := p.supersedeContradictingPeers(ctx, store, entry, alreadySuperseded, embedCached)
		superseded += n
		if yielded {
			return superseded
		}
	}
	return superseded
}

func loadActiveSemanticEntries(ctx context.Context, store *db.Store, limit int) []contradictionEntry {
	rows, err := store.QueryContext(ctx,
		`SELECT id, category, key, value FROM semantic_memory
		 WHERE memory_state = 'active'
		 ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var activeEntries []contradictionEntry
	for rows.Next() {
		var e contradictionEntry
		if rows.Scan(&e.id, &e.category, &e.key, &e.value) == nil {
			activeEntries = append(activeEntries, e)
		}
	}
	return activeEntries
}

func loadContradictionCandidates(ctx context.Context, store *db.Store, entry contradictionEntry, alreadySuperseded map[string]bool, cur core.CurationSettings) []contradictionPeer {
	existRows, err := store.QueryContext(ctx,
		`SELECT id, value FROM semantic_memory
		 WHERE memory_state = 'active' AND category = ? AND id != ? AND `+db.SemanticNotDurable+`
		 ORDER BY updated_at DESC LIMIT ?`,
		entry.category, entry.id, cur.ContradictionPeerLimit)
	if err != nil {
		return nil
	}
	defer func() { _ = existRows.Close() }()

	// Pre-filter with cheap deterministic subjectSimilarity before issuing any embedding call:
	// a pair that fails subjectSimilarity <= threshold can never be superseded regardless of cosine.
	var candidates []contradictionPeer
	for existRows.Next() {
		var existID, existValue string
		if existRows.Scan(&existID, &existValue) != nil {
			continue
		}
		if alreadySuperseded[existID] || existValue == entry.value {
			continue
		}
		if subjectSimilarity(entry.value, existValue, cur.SubjectWordCount) > cur.ContradictionSubjectThreshold {
			candidates = append(candidates, contradictionPeer{id: existID, value: existValue})
		}
	}
	return candidates
}

func (p *ConsolidationPipeline) supersedeContradictingPeers(
	ctx context.Context,
	store *db.Store,
	entry contradictionEntry,
	alreadySuperseded map[string]bool,
	embedCached func(string) []float32,
) (int, bool) {
	cur := p.curation()
	candidates := loadContradictionCandidates(ctx, store, entry, alreadySuperseded, cur)
	if len(candidates) == 0 {
		return 0, false
	}
	newVec := embedCached(entry.value)
	if len(newVec) == 0 {
		return 0, false
	}
	superseded := 0
	for _, cand := range candidates {
		if p.turnBusy() {
			return superseded, true
		}
		existVec := embedCached(cand.value)
		if len(existVec) == 0 || llm.CosineSimilarity(newVec, existVec) <= cur.ContradictionCosineThreshold {
			continue
		}
		if _, err := store.ExecContext(ctx,
			`UPDATE semantic_memory
			    SET memory_state = 'stale',
			        state_reason = 'superseded by newer entry',
			        superseded_by = ?
			  WHERE id = ?`, entry.id, cand.id); err == nil {
			alreadySuperseded[cand.id] = true
			superseded++
		}
	}
	return superseded, false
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
	nowOpSec := db.OperatingTimeSeconds(ctx, store)
	ageSQL := db.OperatingAgeDaysSQL("operating_age_sec", "updated_at", nowOpSec)
	rows, err := store.QueryContext(ctx,
		`SELECT id, category, confidence, `+ageSQL+` as days_stale
		 FROM semantic_memory
		 WHERE memory_state = 'active' AND `+db.SemanticNotDurable)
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

// Phase 5: Importance decay on episodic entries older than ImportanceDecayAgeDays.
func (p *ConsolidationPipeline) phaseImportanceDecay(ctx context.Context, store *db.Store) int {
	decayAgeDays := float64(p.curation().ImportanceDecayAgeDays)
	nowOpSec := db.OperatingTimeSeconds(ctx, store)
	ageSQL := db.OperatingAgeDaysSQL("operating_age_sec", "created_at", nowOpSec)
	rows, err := store.QueryContext(ctx,
		`SELECT id, importance, `+ageSQL+` as age_days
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
		if ageDays <= decayAgeDays {
			continue
		}
		weeksOld := int((ageDays - decayAgeDays) / decayAgeDays)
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
	cur := p.curation()
	pruned := 0

	// Prune semantic entries with confidence < PruneSemanticConfidence.
	res, err := store.ExecContext(ctx,
		`UPDATE semantic_memory SET memory_state = 'pruned', state_reason = 'low confidence'
		 WHERE memory_state = 'active' AND confidence < ? AND `+db.SemanticNotDurable, cur.PruneSemanticConfidence)
	if err == nil {
		n, _ := res.RowsAffected()
		pruned += int(n)
	}

	// Prune episodic entries with importance <= 1 AND operating age > PruneEpisodicAgeDays (KOP-198).
	nowOpSec := db.OperatingTimeSeconds(ctx, store)
	ageSQL := db.OperatingAgeDaysSQL("operating_age_sec", "created_at", nowOpSec)
	res, err = store.ExecContext(ctx,
		`UPDATE episodic_memory SET memory_state = 'pruned', state_reason = 'low importance and old'
		 WHERE memory_state = 'active' AND importance <= 1
		 AND `+ageSQL+` > ?`, cur.PruneEpisodicAgeDays)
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

	// 7a: Orphaned or retired embeddings — source_id not in active/promoted memory rows.
	// Migration 039 normalized all legacy short names; only full names remain.
	res, err := store.ExecContext(ctx,
		`DELETE FROM embeddings WHERE
		 (source_table = 'episodic_memory' AND source_id NOT IN (SELECT id FROM episodic_memory WHERE memory_state IN ('active', 'promoted'))) OR
		 (source_table = 'semantic_memory' AND source_id NOT IN (SELECT id FROM semantic_memory WHERE memory_state = 'active')) OR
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

	// 7b: Orphaned or retired index entries — source_id not in active/promoted source rows.
	res, err = store.ExecContext(ctx,
		`DELETE FROM memory_index WHERE
		 (source_table = 'episodic_memory' AND source_id NOT IN (SELECT id FROM episodic_memory WHERE memory_state IN ('active', 'promoted'))) OR
		 (source_table = 'semantic_memory' AND source_id NOT IN (SELECT id FROM semantic_memory WHERE memory_state = 'active')) OR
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

// Phase0MarkDerivableStale marks tool-output-derived memory entries as stale.
// Tool outputs from derivable tools (list_directory, get_wallet_balance, etc.)
// produce ephemeral facts that become stale quickly. This phase marks any
// episodic entries originating from derivable tools so they do not pollute
// retrieval with outdated facts.
