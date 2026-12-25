package agency

import "testing"

func blockedDecision(id, scope, actionClass string) Decision {
	return Decision{
		CandidateID: id,
		Scope:       scope,
		ActionClass: actionClass,
		Disposition: DispositionBlocked,
		Reason:      "candidate action class is not allowed",
	}
}

func TestStandingBlock_NotifiesOncePerEpisode(t *testing.T) {
	tracker := NewStandingBlockTracker()
	dec := blockedDecision("queue_scheduler_job", "scheduler", "scheduler_admin")

	notifyCount := 0
	for cycle := 0; cycle < 10; cycle++ {
		notify := tracker.RecordCycle([]Decision{dec})
		notifyCount += len(notify)
	}

	if notifyCount != 1 {
		t.Fatalf("expected exactly ONE standing-block notification across 10 blocked cycles, got %d", notifyCount)
	}
}

func TestStandingBlock_ThresholdNotReached(t *testing.T) {
	tracker := NewStandingBlockTracker()
	dec := blockedDecision("queue_scheduler_job", "scheduler", "scheduler_admin")

	notifyCount := 0
	for cycle := 0; cycle < StandingBlockThreshold-1; cycle++ {
		notifyCount += len(tracker.RecordCycle([]Decision{dec}))
	}

	if notifyCount != 0 {
		t.Fatalf("expected no notification before threshold (%d cycles), got %d", StandingBlockThreshold, notifyCount)
	}
}

func TestStandingBlock_ResetWhenBlockClears(t *testing.T) {
	tracker := NewStandingBlockTracker()
	dec := blockedDecision("queue_scheduler_job", "scheduler", "scheduler_admin")

	tracker.RecordCycle([]Decision{dec})
	tracker.RecordCycle([]Decision{dec})
	if got := tracker.RecordCycle(nil); len(got) != 0 {
		t.Fatalf("clear cycle must not notify, got %d", len(got))
	}

	if got := tracker.RecordCycle([]Decision{dec}); len(got) != 0 {
		t.Fatalf("streak should have reset after clear cycle, but it notified after only one further block: %d", len(got))
	}
}

func TestStandingBlock_DistinctCandidatesTrackedSeparately(t *testing.T) {
	tracker := NewStandingBlockTracker()
	a := blockedDecision("job_a", "scheduler", "scheduler_admin")
	b := blockedDecision("job_b", "scheduler", "scheduler_admin")

	var notified []StandingBlockKey
	for cycle := 0; cycle < StandingBlockThreshold; cycle++ {
		if cycle%2 == 0 {
			notified = append(notified, tracker.RecordCycle([]Decision{a})...)
		} else {
			notified = append(notified, tracker.RecordCycle([]Decision{b})...)
		}
	}

	if len(notified) != 0 {
		t.Fatalf("alternating candidates never reach a consecutive streak; expected no notification, got %v", notified)
	}
}

func TestStandingBlock_NonBlockedDispositionIgnored(t *testing.T) {
	tracker := NewStandingBlockTracker()
	allowed := Decision{
		CandidateID: "queue_scheduler_job",
		Scope:       "scheduler",
		ActionClass: "scheduler_admin",
		Disposition: DispositionExecuteAllowed,
	}

	notifyCount := 0
	for cycle := 0; cycle < 10; cycle++ {
		notifyCount += len(tracker.RecordCycle([]Decision{allowed}))
	}

	if notifyCount != 0 {
		t.Fatalf("non-blocked dispositions must never trigger a standing-block notification, got %d", notifyCount)
	}
}
