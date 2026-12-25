package agency

import "strings"

// StandingBlockThreshold is the number of CONSECUTIVE evaluation cycles a given
// candidate must remain blocked before its standing block is surfaced to the
// operator. Three cycles is chosen as the smallest count that distinguishes a
// genuine standing condition (a dead scheduler whose catch-up proposal is
// rejected every tick) from a transient one-or-two-cycle block that resolves on
// its own — below this, surfacing would be the very noise notification_policy
// tuning exists to suppress; above it, a real dead loop stays invisible for too
// long. It is a named constant, not a magic literal, so the tradeoff is in one
// place.
const StandingBlockThreshold = 3

// StandingBlockKey identifies a recurring block by candidate identity, scope,
// and action class. Two blocks with the same tuple are the SAME standing
// condition even across cycles.
type StandingBlockKey struct {
	CandidateID string
	Scope       string
	ActionClass string
}

// StandingBlockKeyForDecision derives the canonical standing-block key for a decision.
func StandingBlockKeyForDecision(d Decision) StandingBlockKey {
	return StandingBlockKey{
		CandidateID: strings.TrimSpace(d.CandidateID),
		Scope:       strings.TrimSpace(d.Scope),
		ActionClass: strings.TrimSpace(d.ActionClass),
	}
}

// StandingBlockTracker counts consecutive-cycle blocks per candidate key and
// decides when a standing block should be surfaced ONCE per episode.
//
// State is intentionally in-memory per-process. The existing agency
// budget/cooldown/parking memory persists in state.db because those windows are
// hours-to-days long and must survive restarts; a consecutive-block STREAK is a
// transient runtime condition measured in single-digit cadence cycles, and
// persisting a per-tick counter would add write contention to an already
// contended state.db for no behavioral gain. A restart resets the streak; if
// the block is truly standing it simply re-accumulates to the threshold and
// re-notifies once — the correct behavior, not a regression.
type StandingBlockTracker struct {
	streaks  map[StandingBlockKey]int
	notified map[StandingBlockKey]bool
}

// NewStandingBlockTracker constructs an empty in-memory standing-block tracker.
func NewStandingBlockTracker() *StandingBlockTracker {
	return &StandingBlockTracker{
		streaks:  map[StandingBlockKey]int{},
		notified: map[StandingBlockKey]bool{},
	}
}

// RecordCycle ingests one evaluation cycle's decisions and returns the keys
// whose standing block crossed the threshold ON THIS CYCLE and have not already
// been notified this episode. Any key NOT blocked this cycle has its streak
// reset (consecutive semantics) and its notified flag cleared so a future
// recurrence is surfaced again. The dedupe is "once per standing-block episode":
// after notifying, the key stays silent until it clears and recurs.
func (t *StandingBlockTracker) RecordCycle(decisions []Decision) []StandingBlockKey {
	blockedThisCycle := map[StandingBlockKey]bool{}
	for _, d := range decisions {
		if d.Disposition != DispositionBlocked {
			continue
		}
		blockedThisCycle[StandingBlockKeyForDecision(d)] = true
	}

	// Reset any key that was being tracked but is no longer blocked: the streak
	// is broken and the episode is over, so it may notify again if it recurs.
	for key := range t.streaks {
		if !blockedThisCycle[key] {
			delete(t.streaks, key)
			delete(t.notified, key)
		}
	}

	var toNotify []StandingBlockKey
	for key := range blockedThisCycle {
		t.streaks[key]++
		if t.streaks[key] >= StandingBlockThreshold && !t.notified[key] {
			t.notified[key] = true
			toNotify = append(toNotify, key)
		}
	}
	return toNotify
}
