// Code organization: part of package db, split from outbound_write_repo.go. The repository owns
// state transitions; this file owns the policy that drives them (backoff and the send loop).
package db

import (
	"context"
	"time"
)

const (
	outboundBackoffBase = 5 * time.Second
	outboundBackoffCap  = 15 * time.Minute
)

// OutboundBackoff is the wait after the given failed attempt: doubling from outboundBackoffBase,
// capped. A target that is down needs room to recover, and a fixed short delay would burn the
// attempt budget in seconds against an outage that lasts minutes.
func OutboundBackoff(attempt int) time.Duration {
	d := outboundBackoffBase
	for i := 1; i < attempt && d < outboundBackoffCap; i++ {
		d *= 2
	}
	return min(d, outboundBackoffCap)
}

// OutboundSender performs the write against the external system. A nil return means the target
// accepted it. It is given the write's idempotency key through the row so a retry after an
// ambiguous failure does not apply twice.
type OutboundSender func(ctx context.Context, w OutboundWrite) error

// OutboundDrainReport counts what one drain pass did.
type OutboundDrainReport struct {
	Succeeded, Retried, DeadLettered int
}

// Drain claims the writes due at now, sends each, and records the outcome. A send error is a
// recorded attempt, not a drain failure; only a failure to record state is returned.
func (r *OutboundWriteRepository) Drain(ctx context.Context, now time.Time, limit int, send OutboundSender) (OutboundDrainReport, error) {
	var report OutboundDrainReport
	claimed, err := r.ClaimDue(ctx, now, limit)
	if err != nil {
		return report, err
	}
	for _, w := range claimed {
		if sendErr := send(ctx, w); sendErr == nil {
			if err := r.RecordSuccess(ctx, w.ID, w.Attempts); err != nil {
				return report, err
			}
			report.Succeeded++
			continue
		} else if err := r.RecordFailure(ctx, w.ID, sendErr.Error(), now, w.Attempts); err != nil {
			return report, err
		}
		if w.Attempts >= w.MaxAttempts {
			report.DeadLettered++
			if r.OnDeadLetter != nil {
				// Report the row as RecordFailure left it, not as ClaimDue returned it, so a
				// subscriber sees the final attempt count and the error that ended the write.
				if dead, err := r.GetByID(ctx, w.ID); err == nil && dead != nil {
					r.OnDeadLetter(*dead)
				}
			}
		} else {
			report.Retried++
		}
	}
	return report, nil
}
