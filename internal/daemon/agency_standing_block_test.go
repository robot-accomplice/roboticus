package daemon

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/agency"
)

func blockedDecision(id, scope, actionClass string) agency.Decision {
	return agency.Decision{
		CandidateID: id,
		Scope:       scope,
		ActionClass: actionClass,
		Disposition: agency.DispositionBlocked,
		Reason:      "candidate action class is not allowed",
	}
}

// TestStandingBlock_NotifiesOncePerEpisode encodes the core invariant: a
// candidate blocked for N consecutive evaluation cycles surfaces to the
// operator exactly ONCE — not once per tick. The whole point of the feature is
// that a recurring block is a standing condition, and per-tick re-notification
// would be the same noise the operator already tunes out.
func TestStandingBlock_NotifiesOncePerEpisode(t *testing.T) {
	tracker := newStandingBlockTracker()
	dec := blockedDecision("queue_scheduler_job", "scheduler", "scheduler_admin")

	notifyCount := 0
	for cycle := 0; cycle < 10; cycle++ {
		notify := tracker.RecordCycle([]agency.Decision{dec})
		notifyCount += len(notify)
	}

	if notifyCount != 1 {
		t.Fatalf("expected exactly ONE standing-block notification across 10 blocked cycles, got %d", notifyCount)
	}
}

// TestStandingBlock_ThresholdNotReached proves we do not cry wolf: a block that
// has not yet recurred for the threshold number of cycles must stay silent.
func TestStandingBlock_ThresholdNotReached(t *testing.T) {
	tracker := newStandingBlockTracker()
	dec := blockedDecision("queue_scheduler_job", "scheduler", "scheduler_admin")

	notifyCount := 0
	for cycle := 0; cycle < standingBlockThreshold-1; cycle++ {
		notifyCount += len(tracker.RecordCycle([]agency.Decision{dec}))
	}

	if notifyCount != 0 {
		t.Fatalf("expected no notification before threshold (%d cycles), got %d", standingBlockThreshold, notifyCount)
	}
}

// TestStandingBlock_ResetWhenBlockClears proves the streak is a CONSECUTIVE
// count: an intervening cycle in which the candidate is no longer blocked
// resets the streak, so the operator is not told about a transient block that
// resolved on its own.
func TestStandingBlock_ResetWhenBlockClears(t *testing.T) {
	tracker := newStandingBlockTracker()
	dec := blockedDecision("queue_scheduler_job", "scheduler", "scheduler_admin")

	// Two blocked cycles (below threshold of 3), then a clear cycle.
	tracker.RecordCycle([]agency.Decision{dec})
	tracker.RecordCycle([]agency.Decision{dec})
	if got := tracker.RecordCycle(nil); len(got) != 0 {
		t.Fatalf("clear cycle must not notify, got %d", len(got))
	}

	// The streak must have reset: one more blocked cycle should not immediately
	// re-cross the threshold (it would if the streak had survived the clear).
	if got := tracker.RecordCycle([]agency.Decision{dec}); len(got) != 0 {
		t.Fatalf("streak should have reset after clear cycle, but it notified after only one further block: %d", len(got))
	}
}

// TestStandingBlock_DistinctCandidatesTrackedSeparately proves keying by
// (candidate identity, scope, action_class): a different candidate's block does
// not advance another candidate's streak.
func TestStandingBlock_DistinctCandidatesTrackedSeparately(t *testing.T) {
	tracker := newStandingBlockTracker()
	a := blockedDecision("job_a", "scheduler", "scheduler_admin")
	b := blockedDecision("job_b", "scheduler", "scheduler_admin")

	var notified []standingBlockKey
	for cycle := 0; cycle < standingBlockThreshold; cycle++ {
		// Alternate which candidate is blocked each cycle. Neither accumulates a
		// consecutive streak, so neither should notify.
		if cycle%2 == 0 {
			notified = append(notified, tracker.RecordCycle([]agency.Decision{a})...)
		} else {
			notified = append(notified, tracker.RecordCycle([]agency.Decision{b})...)
		}
	}

	if len(notified) != 0 {
		t.Fatalf("alternating candidates never reach a consecutive streak; expected no notification, got %v", notified)
	}
}

// TestStandingBlock_NonBlockedDispositionIgnored proves only BLOCKED
// dispositions feed the tracker; an allowed/proposed decision for the same key
// must not advance a standing-block streak.
func TestStandingBlock_NonBlockedDispositionIgnored(t *testing.T) {
	tracker := newStandingBlockTracker()
	allowed := agency.Decision{
		CandidateID: "queue_scheduler_job",
		Scope:       "scheduler",
		ActionClass: "scheduler_admin",
		Disposition: agency.DispositionExecuteAllowed,
	}

	notifyCount := 0
	for cycle := 0; cycle < 10; cycle++ {
		notifyCount += len(tracker.RecordCycle([]agency.Decision{allowed}))
	}

	if notifyCount != 0 {
		t.Fatalf("non-blocked dispositions must never trigger a standing-block notification, got %d", notifyCount)
	}
}

// TestStandingBlock_OperatorTextDescribesBlockAndReason proves the operator
// notification is intelligible rather than the generic outcome fallback: it
// must name the standing condition, the cycle count, and the policy reason that
// blocked the proposal, so the one signal that exposes a dead scheduler is
// actually readable.
func TestStandingBlock_OperatorTextDescribesBlockAndReason(t *testing.T) {
	dec := blockedDecision("queue_scheduler_job", "scheduler", "scheduler_admin")
	dec.Summary = "catch up starved cron job"

	text := agencyOutcomeOperatorText(dec, agencyStandingBlockOutcome, dec.Reason)

	for _, want := range []string{
		dec.Summary,
		dec.Reason,
		fmt.Sprintf("%d", standingBlockThreshold),
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("operator text %q must contain %q", text, want)
		}
	}
}
