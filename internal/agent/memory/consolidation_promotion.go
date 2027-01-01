// Code organization: part of package memory, split from consolidation_phases_lifecycle.go (~500-line cap).
package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

// episodicPromotion promotes groups of similar episodes into semantic rows. It returns the groups
// promoted and the scope rows copied onto the new semantic rows. A group forms only among episodes
// with the same scope set (see consolidation_scope.go), so a promoted row never carries one
// principal's text under another principal's scope.
type promotionEpisode struct {
	id             string
	content        string
	classification string
}

func (p *ConsolidationPipeline) episodicPromotion(ctx context.Context, store *db.Store) (int, int) {
	entries := loadPromotableEpisodes(ctx, store)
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

	cur := p.curation()
	groups, largestGroup := groupSimilarEpisodes(entries, scopeSets, cur.PromotionGroupThreshold, cur.MinPromotionGroup)
	promoted, scopesCopied, outsideGroups, distillAttempts := 0, 0, 0, 0
	for _, group := range groups {
		if p.turnBusy() {
			break
		}
		pDelta, sDelta, oDelta, attempted := p.promoteEpisodeGroup(ctx, store, entries, group, scopeSets, untrusted, distillAttempts)
		if attempted {
			distillAttempts++
		}
		promoted += pDelta
		scopesCopied += sDelta
		outsideGroups += oDelta
	}

	recordEpisodicPromotionNote(ctx, len(entries), promoted, outsideGroups, largestGroup, cur.MinPromotionGroup)
	return promoted, scopesCopied
}

func loadPromotableEpisodes(ctx context.Context, store *db.Store) []promotionEpisode {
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
		return nil
	}
	defer func() { _ = rows.Close() }()

	var entries []promotionEpisode
	for rows.Next() {
		var e promotionEpisode
		if rows.Scan(&e.id, &e.content, &e.classification) == nil {
			entries = append(entries, e)
		}
	}
	return entries
}

func groupSimilarEpisodes(entries []promotionEpisode, scopeSets map[string][]db.Scope, groupThreshold float64, minGroup int) ([][]int, int) {
	texts := make([]string, len(entries))
	for i, e := range entries {
		texts[i] = promotionText(e.content)
	}
	used := make(map[int]bool)
	var groups [][]int
	largestGroup := 0
	for i := 0; i < len(entries); i++ {
		if used[i] {
			continue
		}
		group := []int{i}
		for j := i + 1; j < len(entries); j++ {
			if used[j] || db.ScopeKey(scopeSets[entries[i].id]) != db.ScopeKey(scopeSets[entries[j].id]) {
				continue
			}
			if texts[i] != "" && texts[j] != "" && jaccardSimilarity(texts[i], texts[j]) > groupThreshold {
				group = append(group, j)
			}
		}
		largestGroup = max(largestGroup, len(group))
		if len(group) < minGroup {
			continue
		}
		for _, idx := range group {
			used[idx] = true
		}
		groups = append(groups, group)
	}
	return groups, largestGroup
}

func (p *ConsolidationPipeline) promoteEpisodeGroup(
	ctx context.Context,
	store *db.Store,
	entries []promotionEpisode,
	group []int,
	scopeSets map[string][]db.Scope,
	untrusted map[string]string,
	attemptsSoFar int,
) (promotedDelta, scopesCopied, outsideDelta int, attempted bool) {
	best := longestPromotionEpisode(entries, group)
	semanticValue, attempted := p.distillEpisodeGroup(ctx, entries, group, attemptsSoFar)
	if semanticValue == "" {
		return 0, 0, 0, attempted
	}

	groupScopes := scopeSets[best.id]
	key := scopedSemanticKey(best.content, groupScopes)
	stateReason := promotionReasonDistilled
	source := firstUntrustedGroupSource(entries, group, untrusted)
	if source != "" {
		stateReason = promotionReasonOutside
	} else {
		copied, err := upsertPromotedSemantic(ctx, store, best.classification, key, semanticValue, groupScopes)
		if err != nil {
			log.Warn().Err(err).Msg("consolidation: promotion insert failed")
			return 0, 0, 0, attempted
		}
		scopesCopied = copied
	}

	for _, idx := range group {
		if _, err := store.ExecContext(ctx,
			`UPDATE episodic_memory SET memory_state = 'promoted', state_reason = ?
			 WHERE id = ?`, stateReason, entries[idx].id); err != nil {
			log.Warn().Err(err).Str("id", entries[idx].id).Msg("consolidation: failed to mark episodic as promoted")
		}
	}
	if source != "" {
		return 0, 0, 1, attempted
	}
	return 1, scopesCopied, 0, attempted
}

func longestPromotionEpisode(entries []promotionEpisode, group []int) promotionEpisode {
	best := entries[group[0]]
	for _, idx := range group[1:] {
		if len(entries[idx].content) > len(best.content) {
			best = entries[idx]
		}
	}
	return best
}

func (p *ConsolidationPipeline) distillEpisodeGroup(ctx context.Context, entries []promotionEpisode, group []int, attemptsSoFar int) (string, bool) {
	maxDistill := p.MaxDistillPerRun
	if maxDistill <= 0 {
		maxDistill = p.curation().MaxDistillPerRun
	}
	if p.Distiller == nil || attemptsSoFar >= maxDistill {
		return "", false
	}
	groupTexts := make([]string, len(group))
	for gi, idx := range group {
		groupTexts[gi] = entries[idx].content
	}
	distilled, err := p.Distiller.Distill(ctx, groupTexts)
	if err != nil {
		if errors.Is(err, ErrTrivialDistillCluster) {
			log.Debug().Msg("consolidation: skipped trivial/error-only distillation cluster")
			return "", false
		}
		log.Warn().Err(err).Msg("consolidation: LLM distillation failed, group waits for the next run")
		return "", true
	}
	return distilled, true
}

func firstUntrustedGroupSource(entries []promotionEpisode, group []int, untrusted map[string]string) string {
	for _, idx := range group {
		if src := untrusted[entries[idx].id]; src != "" {
			return src
		}
	}
	return ""
}

func recordEpisodicPromotionNote(ctx context.Context, totalEntries, promoted, outsideGroups, largestGroup, minGroup int) {
	switch {
	case promoted == 0 && outsideGroups > 0:
		notePhase(ctx, phaseEpisodicPromotionName, totalEntries, fmt.Sprintf("%d groups left out: a member came from outside-author text (source extraction stores its facts)", outsideGroups))
	case promoted == 0:
		notePhase(ctx, phaseEpisodicPromotionName, totalEntries, fmt.Sprintf("no group of %d or more similar episodes (largest group %d)", minGroup, largestGroup))
	default:
		notePhase(ctx, phaseEpisodicPromotionName, totalEntries, "")
	}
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
