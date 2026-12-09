package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"kopos/internal/core"
	"kopos/internal/db"

	"github.com/rs/zerolog/log"
)

// The reasons promotion writes on the episodes it promotes. Promotion before 2026-12-09 grouped on
// summary boilerplate and copied raw episodes; it wrote the legacy reasons below, so the repair can
// tell its rows from those of the current rule.
const (
	promotionReasonDistilled = "distilled to semantic"
	promotionReasonHeld      = "distilled, held for review"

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
	_, err = tx.ExecContext(ctx,
		`INSERT INTO memory_repairs (id, rule, source_table, source_id, before_json, action) VALUES (?, ?, ?, ?, ?, ?)`,
		db.NewID(), rule, table, id, string(b), action)
	return err
}

// repairRawSemanticCopies marks stale the semantic rows that promotion copied from a raw episode.
// A raw episode is not a fact (12 such rows in the RCA); the episode itself stays.
func repairRawSemanticCopies(ctx context.Context, store *db.Store) (int, error) {
	return repairEach(ctx, store,
		`SELECT s.id, s.category, s.key, s.value, s.memory_state, s.state_reason FROM semantic_memory s
		  WHERE s.memory_state = 'active' AND s.state_reason = ?
		    AND EXISTS (SELECT 1 FROM episodic_memory e WHERE e.content = s.value)`,
		[]any{legacyPromotedSemanticState}, 6,
		func(tx *sql.Tx, row []any) error {
			id := row[0].(string)
			if err := recordRepair(ctx, tx, repairRawCopy, "semantic_memory", id, "memory_state=stale",
				map[string]any{"category": row[1], "key": row[2], "value": row[3], "memory_state": row[4], "state_reason": row[5]}); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx,
				`UPDATE semantic_memory SET memory_state = 'stale', state_reason = ? WHERE id = ?`,
				"repair: "+repairRawCopy, id)
			return err
		})
}

// repairRawReviewCandidates rejects pending review candidates whose value is a raw episode: an
// operator approving one would write a raw episode into semantic memory (21 of 23 in the RCA).
func repairRawReviewCandidates(ctx context.Context, store *db.Store) (int, error) {
	return repairEach(ctx, store,
		`SELECT q.id, q.category, q.key, q.value FROM memory_review_queue q
		  WHERE q.status = ? AND q.origin = ?
		    AND EXISTS (SELECT 1 FROM episodic_memory e WHERE e.content = q.value)`,
		[]any{ReviewPending, string(ReviewOriginConsolidation)}, 4,
		func(tx *sql.Tx, row []any) error {
			id := row[0].(string)
			if err := recordRepair(ctx, tx, repairRawReview, "memory_review_queue", id, "status=rejected",
				map[string]any{"category": row[1], "key": row[2], "value": row[3], "status": ReviewPending}); err != nil {
				return err
			}
			ok, err := db.NewMemoryReviewRepository(tx).Decide(ctx, id, ReviewRejected, repairDecidedBy, "repair: the value is a raw episode, not a fact")
			if err == nil && !ok {
				err = fmt.Errorf("review candidate %s was decided by another caller", id)
			}
			return err
		})
}

// repairLegacyPromotions returns to active the episodes that the old promotion rule marked
// promoted (133 in the RCA, mostly grouped on boilerplate), so the current rule groups them again.
func repairLegacyPromotions(ctx context.Context, store *db.Store) (int, error) {
	return repairEach(ctx, store,
		`SELECT id, memory_state, state_reason FROM episodic_memory WHERE memory_state = 'promoted' AND state_reason IN (?, ?)`,
		[]any{legacyPromotionReasonCopied, legacyPromotionReasonHeld}, 3,
		func(tx *sql.Tx, row []any) error {
			id := row[0].(string)
			if err := recordRepair(ctx, tx, repairLegacyPromoted, "episodic_memory", id, "memory_state=active",
				map[string]any{"memory_state": row[1], "state_reason": row[2]}); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx,
				`UPDATE episodic_memory SET memory_state = 'active', state_reason = ? WHERE id = ?`,
				"repair: "+repairLegacyPromoted, id)
			return err
		})
}

// repairEach reads the rows a rule matches, then repairs each in its own transaction, so one
// failure leaves the rows before it repaired and recorded.
func repairEach(ctx context.Context, store *db.Store, query string, args []any, cols int, fix func(*sql.Tx, []any) error) (int, error) {
	rows, err := store.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, core.WrapError(core.ErrDatabase, "repair: select", err)
	}
	var matched [][]any
	for rows.Next() {
		vals := make([]sql.NullString, cols)
		ptrs := make([]any, cols)
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if rows.Scan(ptrs...) != nil {
			continue
		}
		row := make([]any, cols)
		for i, v := range vals {
			row[i] = v.String
		}
		matched = append(matched, row)
	}
	_ = rows.Close()
	n := 0
	for _, row := range matched {
		if err := store.InTx(ctx, func(tx *sql.Tx) error { return fix(tx, row) }); err != nil {
			return n, core.WrapError(core.ErrDatabase, "repair: fix row", err)
		}
		n++
	}
	return n, nil
}
