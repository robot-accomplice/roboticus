package memory

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// The review queue holds memory candidates made from outside-author text until the operator
// decides them (KOP-311). Only `roboticus memory review` decided them, and items waited for weeks. Each
// curation run now expires the items older than memory.review.expiry_hours and tells the operator
// once about the items held since the last notice (dreaming plan F6, docs/design/dreaming-f6-sources.md).

// phaseReviewQueueName names the review queue step in the curation record.
const phaseReviewQueueName = "review_queue"

// reviewExpiryDecider is decided_by of an expired candidate.
const reviewExpiryDecider = "expiry"

// phaseReviewQueue expires old candidates and announces new ones. It returns how many expired and
// how many it announced.
func (p *ConsolidationPipeline) phaseReviewQueue(ctx context.Context, store *db.Store) (expired, announced int) {
	expiry := p.ReviewExpiry
	if expiry <= 0 {
		expiry = core.MemoryReviewConfig{}.Expiry()
	}
	repo := db.NewMemoryReviewRepository(store)
	now := time.Now()
	expired, err := repo.ExpirePending(ctx, now.Add(-expiry).UnixMilli(), reviewExpiryDecider,
		fmt.Sprintf("nobody decided within %s (memory.review.expiry_hours)", expiry))
	if err != nil {
		log.Warn().Err(err).Msg("memory review: could not expire old candidates")
		notePhase(ctx, phaseReviewQueueName, 0, "could not expire old candidates: "+err.Error())
		return 0, 0
	}
	ids, oldest, err := repo.Unannounced(ctx)
	switch {
	case err != nil:
		notePhase(ctx, phaseReviewQueueName, expired, "could not read unannounced candidates: "+err.Error())
		return expired, 0
	case len(ids) == 0:
		notePhase(ctx, phaseReviewQueueName, expired, "no new candidate to announce")
		return expired, 0
	case p.ReviewNotice == nil:
		notePhase(ctx, phaseReviewQueueName, expired, fmt.Sprintf("%d new candidates not announced: no operator notice in this run", len(ids)))
		return expired, 0
	}
	if err := p.ReviewNotice(ctx, ReviewNoticeText(len(ids), time.UnixMilli(oldest).Add(expiry))); err != nil {
		log.Warn().Err(err).Int("candidates", len(ids)).Msg("memory review: the operator notice failed; the next run tries again")
		notePhase(ctx, phaseReviewQueueName, expired, fmt.Sprintf("%d new candidates not announced: %v", len(ids), err))
		return expired, 0
	}
	if err := repo.MarkAnnounced(ctx, ids); err != nil {
		log.Warn().Err(err).Msg("memory review: notice sent, but not recorded; the next run may send it again")
	}
	log.Info().Int("candidates", len(ids)).Msg("memory review: operator told of new candidates")
	notePhase(ctx, phaseReviewQueueName, expired, "")
	return expired, len(ids)
}

// ReviewNoticeText is the one notice for n new candidates; the first expires at first.
func ReviewNoticeText(n int, first time.Time) string {
	what := "1 memory candidate waits"
	if n != 1 {
		what = fmt.Sprintf("%d memory candidates wait", n)
	}
	return fmt.Sprintf("Memory review: %s for your decision. Each came from text that an outside author wrote, "+
		"and it may hold instructions, so it enters memory only if you approve it. "+
		"A candidate that nobody decides expires. The first expires on %s. To see and decide them, open Memory -> Review Queue in the dashboard or run: roboticus memory review",
		what, first.UTC().Format("2006-01-02 15:04 UTC"))
}
