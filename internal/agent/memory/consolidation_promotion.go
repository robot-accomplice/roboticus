// Code organization: part of package memory, split from consolidation_phases_lifecycle.go (~500-line cap).
package memory

import (
	"context"
	"fmt"
	"strings"

	"kopos/internal/db"

	"github.com/rs/zerolog/log"
)

// episodicPromotion promotes groups of similar episodes into semantic rows. It returns the groups
// promoted and the scope rows copied onto the new semantic rows. A group forms only among episodes
// with the same scope set (see consolidation_scope.go), so a promoted row never carries one
// principal's text under another principal's scope.
func (p *ConsolidationPipeline) episodicPromotion(ctx context.Context, store *db.Store) (int, int) {
	// An episode summary (dreaming plan F2) is not promoted: it is the record of one turn, and it
	// goes with its session. A promoted copy would outlive the session's deletion.
	rows, err := store.QueryContext(ctx,
		`SELECT id, content, classification FROM episodic_memory
		 WHERE memory_state = 'active'
		   AND classification <> '`+db.EpisodeSummaryClassification+`'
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

	// Find groups of 3+ similar entries (Jaccard > PromotionGroupThreshold over promotionText) with the
	// same scope set.
	texts := make([]string, len(entries))
	for i, e := range entries {
		texts[i] = promotionText(e.content)
	}
	promoted, scopesCopied, outsideGroups := 0, 0, 0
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
			if texts[i] != "" && texts[j] != "" && jaccardSimilarity(texts[i], texts[j]) > PromotionGroupThreshold {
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

		// The semantic value is the distilled fact. A raw episode is not a fact: copying the longest
		// member made 12 semantic rows that were whole episode summaries (RCA 2026-12-09). A group
		// that is not distilled (no distiller, the per-run cap, or an error) stays active for the next run.
		maxDistill := p.MaxDistillPerRun
		if maxDistill <= 0 {
			maxDistill = 5
		}
		semanticValue := ""
		if p.Distiller != nil && promoted < maxDistill {
			groupTexts := make([]string, len(group))
			for gi, idx := range group {
				groupTexts[gi] = entries[idx].content
			}
			if distilled, err := p.Distiller.Distill(ctx, groupTexts); err == nil && distilled != "" {
				semanticValue = distilled
			} else if err != nil {
				log.Debug().Err(err).Msg("consolidation: LLM distillation failed, group waits for the next run")
			}
		}
		if semanticValue == "" {
			continue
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
		stateReason := promotionReasonDistilled
		source := ""
		for _, idx := range group {
			if src := untrusted[entries[idx].id]; src != "" {
				source = src
				break
			}
		}
		if source != "" {
			// A member was made from outside-author text (KOP-311). Its text is data, and source
			// extraction stores its facts with their source (dreaming plan F6), so the group is
			// neither promoted nor held for the operator: the queue held 23 such groups on a live
			// store and none was worth a decision. The members are marked, so no run groups them again.
			// A source fact limits the turn that recalls it (session.SetRecalledOutside and
			// recall_memory), so an instruction in the outside text cannot act through memory.
			stateReason = promotionReasonOutside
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
		if source != "" {
			outsideGroups++
			continue
		}
		promoted++
	}
	if promoted == 0 && outsideGroups > 0 {
		notePhase(ctx, phaseEpisodicPromotionName, len(entries), fmt.Sprintf("%d groups left out: a member came from outside-author text (source extraction stores its facts)", outsideGroups))
	} else if promoted == 0 {
		notePhase(ctx, phaseEpisodicPromotionName, len(entries), fmt.Sprintf("no group of %d or more similar episodes (largest group %d)", minPromotionGroup, largestGroup))
	} else {
		notePhase(ctx, phaseEpisodicPromotionName, len(entries), "")
	}
	return promoted, scopesCopied
}

// promotionLabels are the summary fields that say what an episode was about.
var promotionLabels = []string{"Goal: ", "Learnings: ", "FixPatterns: "}

// promotionText is the part of an episode that grouping compares: the goal, learnings and fix
// patterns of a stored summary (EpisodeSummary.FormatForStorage). The labels, the outcome and the
// run metadata (actions, model, turn counts) are the same in most summaries, and grouping on them
// made unrelated episodes look alike: 195 of 703 pairs of live summaries passed on them alone (RCA
// 2026-12-09). Text not in the summary format is compared whole.
func promotionText(content string) string {
	if !strings.HasPrefix(content, promotionLabels[0]) {
		return content
	}
	var parts []string
	for _, seg := range strings.Split(content, " | ") {
		for _, label := range promotionLabels {
			if strings.HasPrefix(seg, label) {
				parts = append(parts, strings.TrimPrefix(seg, label))
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}
