package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

// The reasons promotion writes on the episodes it promotes. Promotion before 2026-12-09 grouped on
// summary boilerplate and copied raw episodes; it wrote the legacy reasons below, so the repair can
// tell its rows from those of the current rule.
const (
	promotionReasonDistilled = "distilled to semantic"
	// promotionReasonOutside: a member was made from outside-author text. Source extraction stores the
	// facts of that text with their source (dreaming plan F6), so the group is not promoted or held.
	promotionReasonOutside = "outside source: facts come from source extraction"

	legacyPromotionReasonCopied = "consolidated to semantic"
	legacyPromotionReasonHeld   = "held for review"
	legacyPromotedSemanticState = "promoted from episodic"

	phaseRepairName      = "repair"
	repairDecidedBy      = "curation_repair"
	repairRawCopy        = "raw_episode_copy"
	repairRawReview      = "raw_episode_review"
	repairLegacyPromoted = "legacy_promotion"
)

// phaseRepair corrects stored memory that older code wrote wrongly (RCA 2026-12-09). Each rule
// matches only rows the current code cannot write, so the step is safe to run every cycle and
// changes nothing once the store is clean. Each change is recorded in memory_repairs with the
// bytes it replaced. It runs before promotion, so reversed promotions are grouped again by the
// current rule in the same run.
//
// Knowledge facts that span several sentences (the old extractor) are not repaired yet. On a copy of
// a live store, one such fact held three stated answers that no other row holds, and deleting it
// lowered recall from 77 to 74 of 117 cases (2026-12-09). Extraction from the conversation
// (dreaming plan phase 1) must store those facts first.
func (p *ConsolidationPipeline) phaseRepair(ctx context.Context, store *db.Store) int {
	rules := []struct {
		name string
		run  func(context.Context, *db.Store) (int, error)
	}{
		{repairRawCopy, repairRawSemanticCopies},
		{repairRawReview, repairRawReviewCandidates},
		{repairLegacyPromoted, repairLegacyPromotions},
	}
	total := 0
	for _, r := range rules {
		n, err := r.run(ctx, store)
		if err != nil {
			log.Warn().Err(err).Str("rule", r.name).Msg("consolidation: repair rule failed")
			continue
		}
		if n > 0 {
			log.Info().Str("rule", r.name).Int("repaired", n).Msg("consolidation: memory repaired")
		}
		total += n
	}
	if total == 0 {
		notePhase(ctx, phaseRepairName, 0, "no row matched a repair rule")
	}
	return total
}

// recordRepair writes one repair with the bytes it replaced, in the caller's transaction.
func recordRepair(ctx context.Context, tx *sql.Tx, rule, table, id, action string, before map[string]any) error {
	b, err := json.Marshal(before)
	if err != nil {
		return err
	}
	return db.NewMemoryRepairRepository(tx).Record(ctx, rule, table, id, action, string(b))
}

// repairRawSemanticCopies marks stale the semantic rows that promotion copied from a raw episode.
// A raw episode is not a fact (12 such rows in the RCA); the episode itself stays.
func repairRawSemanticCopies(ctx context.Context, store *db.Store) (int, error) {
	rows, err := db.NewMemoryRepairRepository(store).RawSemanticCopies(ctx, legacyPromotedSemanticState)
	return repairEach(ctx, store, rows, err, func(tx *sql.Tx, m db.MemoryRepairRow) error {
		if err := recordRepair(ctx, tx, repairRawCopy, "semantic_memory", m.ID, "memory_state=stale",
			map[string]any{"category": m.Category, "key": m.Key, "value": m.Value, "memory_state": m.State, "state_reason": m.Reason}); err != nil {
			return err
		}
		return db.NewMemoryRepairRepository(tx).MarkSemanticStale(ctx, m.ID, "repair: "+repairRawCopy)
	})
}

// repairRawReviewCandidates rejects pending review candidates whose value is a raw episode: an
// operator approving one would write a raw episode into semantic memory (21 of 23 in the RCA).
func repairRawReviewCandidates(ctx context.Context, store *db.Store) (int, error) {
	rows, err := db.NewMemoryRepairRepository(store).RawReviewCandidates(ctx, ReviewPending, ReviewOriginConsolidation)
	return repairEach(ctx, store, rows, err, func(tx *sql.Tx, m db.MemoryRepairRow) error {
		if err := recordRepair(ctx, tx, repairRawReview, "memory_review_queue", m.ID, "status=rejected",
			map[string]any{"category": m.Category, "key": m.Key, "value": m.Value, "status": ReviewPending}); err != nil {
			return err
		}
		ok, err := db.NewMemoryReviewRepository(tx).Decide(ctx, m.ID, ReviewRejected, repairDecidedBy, "repair: the value is a raw episode, not a fact")
		if err == nil && !ok {
			err = fmt.Errorf("review candidate %s was decided by another caller", m.ID)
		}
		return err
	})
}

// repairLegacyPromotions returns to active the episodes that the old promotion rule marked
// promoted (133 in the RCA, mostly grouped on boilerplate), so the current rule groups them again.
func repairLegacyPromotions(ctx context.Context, store *db.Store) (int, error) {
	rows, err := db.NewMemoryRepairRepository(store).PromotedEpisodes(ctx, legacyPromotionReasonCopied, legacyPromotionReasonHeld)
	return repairEach(ctx, store, rows, err, func(tx *sql.Tx, m db.MemoryRepairRow) error {
		if err := recordRepair(ctx, tx, repairLegacyPromoted, "episodic_memory", m.ID, "memory_state=active",
			map[string]any{"memory_state": m.State, "state_reason": m.Reason}); err != nil {
			return err
		}
		return db.NewMemoryRepairRepository(tx).ReactivateEpisode(ctx, m.ID, "repair: "+repairLegacyPromoted)
	})
}

// repairEach repairs each matched row in its own transaction, so one failure leaves the rows before
// it repaired and recorded.
func repairEach(ctx context.Context, store *db.Store, matched []db.MemoryRepairRow, err error, fix func(*sql.Tx, db.MemoryRepairRow) error) (int, error) {
	if err != nil {
		return 0, core.WrapError(core.ErrDatabase, "repair: select", err)
	}
	n := 0
	for _, m := range matched {
		if err := store.InTx(ctx, func(tx *sql.Tx) error { return fix(tx, m) }); err != nil {
			return n, core.WrapError(core.ErrDatabase, "repair: fix row", err)
		}
		n++
	}
	return n, nil
}
