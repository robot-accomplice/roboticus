package memory

import (
	"context"
	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// phaseRetireRepliesName names the reply retirement step in the curation record.
const phaseRetireRepliesName = "reply_knowledge_retired"

// replyRetiredReason is the state_reason of a retired reply row.
const replyRetiredReason = "assistant reply, not a fact: replaced by extracted facts"

// phaseRetireReplies marks the reply rows (semantic category "knowledge") stale: they are the
// assistant's prose, not facts (dreaming plan F1, issue #32). It runs only when fact extraction is
// on and no principal message waits for it. A reply row can hold a stated fact that no other row
// holds (on a store copy, 2026-12-09, retiring them first lowered recall from 67 to 63 of 117), so
// the rows go only after the facts are stored. It runs on every curation, so a reply row that a
// later review approval writes is retired too.
func (p *ConsolidationPipeline) phaseRetireReplies(ctx context.Context, store *db.Store) int {
	cfg := p.FactExtraction
	if !cfg.Enabled || p.FactExtractor == nil {
		notePhase(ctx, phaseRetireRepliesName, 0, "waits: fact extraction does not run, and the reply rows may hold facts no other row holds")
		return 0
	}
	pending, err := pendingFactUnits(ctx, store, 1, cfg.MaxAttempts, 0, p.describesImages(ctx))
	if err != nil {
		notePhase(ctx, phaseRetireRepliesName, 0, "could not read the extraction backlog: "+err.Error())
		return 0
	}
	if len(pending) > 0 {
		notePhase(ctx, phaseRetireRepliesName, 0, "waits: principal messages still wait for fact extraction")
		return 0
	}
	n, err := db.NewFactRepository(store).RetireSemanticCategory(ctx, db.ReplyKnowledgeCategory, replyRetiredReason)
	if err != nil {
		log.Warn().Err(err).Msg("reply retirement failed")
		notePhase(ctx, phaseRetireRepliesName, 0, "retire failed: "+err.Error())
		return 0
	}
	if n == 0 {
		notePhase(ctx, phaseRetireRepliesName, 0, "no active reply row")
	} else {
		notePhase(ctx, phaseRetireRepliesName, n, "")
	}
	return n
}
