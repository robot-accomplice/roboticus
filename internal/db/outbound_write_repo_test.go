package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

// Offset an hour forward: enqueue stamps next_retry_at from the real clock, so a fixed past date would never be due.
var outboundT0 = time.Now().UTC().Add(time.Hour)

func failingTarget(msg string) OutboundSender {
	return func(context.Context, OutboundWrite) error { return errors.New(msg) }
}

func healthyTarget(context.Context, OutboundWrite) error { return nil }

func enqueueOutbound(t *testing.T, repo *OutboundWriteRepository, maxLen int) string {
	t.Helper()
	id, err := repo.Enqueue(context.Background(), OutboundWrite{Target: "tracker", Payload: `{"issue":"X-1"}`, MaxAttempts: maxLen})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return id
}

// The ticket's problem: a write to a down target was lost. A failed attempt must leave the write
// queued, not due before its backoff, and due again after it.
func TestOutboundWrite_FailingTargetIsRetriedAfterBackoff(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 3)

	rep, err := repo.Drain(ctx, outboundT0, 10, failingTarget("503 tracker down"))
	if err != nil || rep.Retried != 1 || rep.DeadLettered != 0 {
		t.Fatalf("first drain = %+v, %v; want one retry", rep, err)
	}
	got, _ := repo.GetByID(ctx, id)
	if got.Status != OutboundPending || got.Attempts != 1 || got.LastError != "503 tracker down" {
		t.Fatalf("after failure: %+v", got)
	}

	if rep, _ = repo.Drain(ctx, outboundT0.Add(OutboundBackoff(1)-time.Second), 10, failingTarget("x")); rep.Retried+rep.DeadLettered+rep.Succeeded != 0 {
		t.Errorf("write retried before its backoff elapsed: %+v", rep)
	}
	if rep, _ = repo.Drain(ctx, outboundT0.Add(OutboundBackoff(1)), 10, healthyTarget); rep.Succeeded != 1 {
		t.Fatalf("write not retried once the target recovered: %+v", rep)
	}
	if got, _ = repo.GetByID(ctx, id); got.Status != OutboundSucceeded {
		t.Errorf("status = %q, want succeeded", got.Status)
	}
}

// A write that never succeeds must stop at the attempt limit and wait for an operator, otherwise a
// permanently broken target is hammered forever.
func TestOutboundWrite_DeadLettersAtAttemptLimit(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 3)

	now := outboundT0
	var last OutboundDrainReport
	for i := 0; i < 3; i++ {
		last, _ = repo.Drain(ctx, now, 10, failingTarget("boom"))
		now = now.Add(time.Hour)
	}
	if last.DeadLettered != 1 {
		t.Fatalf("third failure did not dead-letter: %+v", last)
	}
	got, _ := repo.GetByID(ctx, id)
	if got.Status != OutboundDeadLetter || got.Attempts != 3 {
		t.Fatalf("got %+v, want dead_letter after 3 attempts", got)
	}
	if rep, _ := repo.Drain(ctx, now.Add(24*time.Hour), 10, healthyTarget); rep.Succeeded != 0 {
		t.Errorf("a dead-lettered write was sent without an operator replay")
	}
}

// Replay is the operator's recovery path: after the target is fixed, the same write must go through
// with its original payload, and the trail must show the whole story in order.
func TestOutboundWrite_ReplayedDeadLetterSucceeds(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 1)
	_, _ = repo.Drain(ctx, outboundT0, 10, failingTarget("403 token revoked"))

	later := outboundT0.Add(time.Hour)
	if n, err := repo.ReplayDeadLetter(ctx, id, later); err != nil || n != 1 {
		t.Fatalf("replay = %d, %v", n, err)
	}
	var sent OutboundWrite
	rep, _ := repo.Drain(ctx, later, 10, func(_ context.Context, w OutboundWrite) error { sent = w; return nil })
	if rep.Succeeded != 1 || sent.Payload != `{"issue":"X-1"}` {
		t.Fatalf("replay drain = %+v, sent %+v", rep, sent)
	}
	if got, _ := repo.GetByID(ctx, id); got.Status != OutboundSucceeded || got.LastError != "" {
		t.Errorf("after replay: %+v", got)
	}
	if n, _ := repo.ReplayDeadLetter(ctx, id, later); n != 0 {
		t.Errorf("replayed a write that is not dead-lettered")
	}
}

// A replayed write that still fails must go straight back to dead-letter, not loop: replay re-arms
// one attempt, it does not reset the budget.
func TestOutboundWrite_ReplayAgainstStillFailingTargetDeadLettersAgain(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 2)
	now := outboundT0
	for i := 0; i < 2; i++ {
		_, _ = repo.Drain(ctx, now, 10, failingTarget("down"))
		now = now.Add(time.Hour)
	}
	if n, _ := repo.ReplayAllDeadLetters(ctx, now); n != 1 {
		t.Fatalf("replay all = %d", n)
	}
	rep, _ := repo.Drain(ctx, now, 10, failingTarget("still down"))
	if rep.DeadLettered != 1 {
		t.Fatalf("replayed write against a failing target: %+v", rep)
	}
	if got, _ := repo.GetByID(ctx, id); got.Status != OutboundDeadLetter || got.Attempts != 3 {
		t.Errorf("got %+v", got)
	}
}

// The reason the attempts table exists: the queue row keeps only the last error, so without one row
// per attempt the first two distinct failures would be unrecoverable after the fact.
func TestOutboundWrite_EachAttemptHasItsOwnRecordedOutcome(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 3)

	errs := []string{"timeout", "429 rate limited", ""}
	now := outboundT0
	for _, e := range errs {
		send := OutboundSender(healthyTarget)
		if e != "" {
			send = failingTarget(e)
		}
		if _, err := repo.Drain(ctx, now, 10, send); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Hour)
	}

	trail, err := repo.Attempts(ctx, id)
	if err != nil || len(trail) != 3 {
		t.Fatalf("trail = %+v, %v; want 3 rows", trail, err)
	}
	want := []struct{ outcome, err string }{{AttemptFailed, "timeout"}, {AttemptFailed, "429 rate limited"}, {AttemptSucceeded, ""}}
	for i, w := range want {
		if trail[i].AttemptNo != i+1 || trail[i].Outcome != w.outcome || trail[i].Error != w.err {
			t.Errorf("attempt %d = %+v, want outcome %q error %q", i+1, trail[i], w.outcome, w.err)
		}
	}
	if got, _ := repo.GetByID(ctx, id); got.LastError != "" {
		t.Errorf("last_error %q survived a success", got.LastError)
	}
}

// Two workers on one state.db must not both send the same write: a double write to a tracker is
// worse than a delayed one. The second claim must get nothing until the lease expires.
func TestOutboundWrite_ClaimedWriteIsNotClaimedTwiceUntilLeaseExpires(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 3)

	if c, _ := repo.ClaimDue(ctx, outboundT0, 10); len(c) != 1 {
		t.Fatalf("first claim = %d", len(c))
	}
	if c, _ := repo.ClaimDue(ctx, outboundT0.Add(OutboundLease-time.Second), 10); len(c) != 0 {
		t.Errorf("a live in_flight write was claimed again")
	}
	c, _ := repo.ClaimDue(ctx, outboundT0.Add(OutboundLease), 10)
	if len(c) != 1 || c[0].ID != id || c[0].Attempts != 2 {
		t.Errorf("a write stranded by a dead worker was not recovered: %+v", c)
	}
}

// Recording an outcome for a write nobody claimed would put a false row in the trail.
func TestOutboundWrite_OutcomeRefusedForUnclaimedWrite(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 3)

	if err := repo.RecordSuccess(ctx, id, 1); err == nil || !strings.Contains(err.Error(), "not in_flight") {
		t.Errorf("RecordSuccess on a pending write = %v", err)
	}
	if trail, _ := repo.Attempts(ctx, id); len(trail) != 0 {
		t.Errorf("refused outcome still wrote %d trail rows", len(trail))
	}
}

// The database, not a mutex, must stop a duplicate keyed write, yet keyless writes must coexist.
func TestOutboundWrite_IdempotencyKeyUniqueOnlyWhenSet(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := repo.Enqueue(ctx, OutboundWrite{Target: "t", Payload: "p"}); err != nil {
			t.Fatalf("keyless write %d rejected: %v", i, err)
		}
	}
	keyed := OutboundWrite{Target: "t", Payload: "p", IdempotencyKey: "k1"}
	if _, err := repo.Enqueue(ctx, keyed); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Enqueue(ctx, keyed); err == nil {
		t.Error("a repeated idempotency key was accepted")
	}
}

func TestOutboundBackoff_DoublesAndIsCapped(t *testing.T) {
	if OutboundBackoff(2) != 2*OutboundBackoff(1) {
		t.Errorf("backoff does not double: %v then %v", OutboundBackoff(1), OutboundBackoff(2))
	}
	if OutboundBackoff(50) != outboundBackoffCap {
		t.Errorf("backoff not capped: %v", OutboundBackoff(50))
	}
}

// Dead letters are operator work, so the operator surface must list them with the count and the
// oldest age, and age-based pruning must never delete them.
func TestOutboundWrite_OperatorSurfaceAndRetention(t *testing.T) {
	store := openTestStore(t)
	repo := NewOutboundWriteRepository(store)
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 1)
	_, _ = repo.Drain(ctx, outboundT0, 10, failingTarget("gone"))
	enqueueOutbound(t, repo, 1) // still pending: not an operator item

	count, oldest, err := repo.DeadLetterSummary(ctx)
	if err != nil || count != 1 || oldest == "" {
		t.Fatalf("summary = %d %q %v", count, oldest, err)
	}
	dead, err := repo.ListByStatus(ctx, OutboundDeadLetter, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(dead) != 1 {
		t.Fatalf("listed %d dead letters, want 1", len(dead))
	}
	if dead[0].ID != id || dead[0].LastError != "gone" {
		t.Errorf("listed %q err %q, want only %q", dead[0].ID, dead[0].LastError, id)
	}

	// A status the queue does not use is refused, not answered with an empty list: a typo in a
	// route parameter must read as a bad request, never as an empty queue.
	if _, err := repo.ListByStatus(ctx, "nonsense", 10); !errors.Is(err, ErrUnknownOutboundStatus) {
		t.Errorf("ListByStatus(nonsense) err = %v, want ErrUnknownOutboundStatus", err)
	}

	// The prune is status-guarded: it must clear succeeded rows and leave the dead letter.
	counts, err := repo.Counts(ctx)
	if err != nil || counts[OutboundDeadLetter] != 1 || counts[OutboundPending] != 1 {
		t.Fatalf("counts = %v %v", counts, err)
	}
	removed, err := repo.PruneSucceeded(ctx, outboundT0.Add(time.Hour))
	if err != nil || removed != 0 {
		t.Fatalf("prune with no succeeded rows = %d %v", removed, err)
	}
	if after, _, err := repo.DeadLetterSummary(ctx); err != nil || after != 1 {
		t.Errorf("dead letter count after prune = %d %v, want 1", after, err)
	}

	if c := retentionClassification["outbound_write_queue"]; c.bucket != retentionStaticExempt {
		t.Errorf("queue classification = %+v", c)
	}
	if c := retentionClassification["outbound_write_attempts"]; c.bucket != retentionUserDecided {
		t.Errorf("attempts classification = %+v", c)
	}
}

// interleavingQuerier runs beforeFirstExec once, immediately before the first ExecContext. ClaimDue
// SELECTs the due rows and then UPDATEs each one, so this lands a competing worker's whole claim in
// the window between the two statements. That window is the race the lease cannot see: both workers
// SELECT the same pending row, and only the conditional UPDATE can tell the loser it lost.
type interleavingQuerier struct {
	Querier
	beforeFirstExec func()
	done            bool
}

func (q *interleavingQuerier) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if !q.done {
		q.done = true
		q.beforeFirstExec()
	}
	return q.Querier.ExecContext(ctx, query, args...)
}

// TestOutboundWrite_LosesTheClaimRaceRatherThanSendingTwice covers the CAS guard in ClaimDue, which
// the sequential two-claim test cannot reach: once a claim has committed, the row is in_flight with a
// future next_retry_at, so the second SELECT excludes it and the UPDATE's WHERE clause never decides
// anything. Here both workers SELECT the row while it is still pending. The loser's UPDATE must match
// zero rows and the loser must claim nothing, because an external write sent twice cannot be undone.
func TestOutboundWrite_LosesTheClaimRaceRatherThanSendingTwice(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	winner := NewOutboundWriteRepository(store)
	id := enqueueOutbound(t, winner, 3)

	var won []OutboundWrite
	loser := NewOutboundWriteRepository(&interleavingQuerier{Querier: store, beforeFirstExec: func() {
		c, err := winner.ClaimDue(ctx, outboundT0, 10)
		if err != nil {
			t.Errorf("competing claim: %v", err)
		}
		won = c
	}})

	lost, err := loser.ClaimDue(ctx, outboundT0, 10)
	if err != nil {
		t.Fatalf("racing claim: %v", err)
	}
	if len(won) != 1 || won[0].ID != id {
		t.Fatalf("the first worker did not claim the write: %+v", won)
	}
	if len(lost) != 0 {
		t.Errorf("both workers claimed %s, so the target would be written twice", id)
	}
	got, err := winner.GetByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempts != 1 {
		t.Errorf("attempts = %d after one real claim, want 1: the losing UPDATE still changed the row", got.Attempts)
	}
}

// A worker that dies mid-write records nothing. Without a row for the attempt it consumed, the
// trail skips an attempt number and the gap does not say why: the reader cannot tell a crash from a
// bug in the recorder. The reclaim must file the abandoned attempt with its cause.
func TestOutboundWrite_ExpiredLeaseIsRecordedInTheTrail(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 3)

	if c, _ := repo.ClaimDue(ctx, outboundT0, 10); len(c) != 1 {
		t.Fatalf("first claim did not take the write")
	}
	// The worker dies here: no RecordSuccess, no RecordFailure.
	c, err := repo.ClaimDue(ctx, outboundT0.Add(OutboundLease), 10)
	if err != nil || len(c) != 1 {
		t.Fatalf("reclaim = %+v, %v", c, err)
	}
	if err := repo.RecordSuccess(ctx, id, c[0].Attempts); err != nil {
		t.Fatal(err)
	}

	trail, err := repo.Attempts(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(trail) != 2 {
		t.Fatalf("trail = %+v; want the abandoned attempt and the live one", trail)
	}
	if trail[0].AttemptNo != 1 || trail[0].Outcome != AttemptFailed {
		t.Errorf("attempt 1 = %+v, want a failed row: the lost attempt left a gap", trail[0])
	}
	if !strings.Contains(trail[0].Error, "lease expired") {
		t.Errorf("attempt 1 error = %q, want the cause named", trail[0].Error)
	}
	if trail[1].AttemptNo != 2 || trail[1].Outcome != AttemptSucceeded {
		t.Errorf("attempt 2 = %+v, want the live worker's success", trail[1])
	}
}

// A worker that overran its lease comes back to a row another worker now holds. Its outcome belongs
// to the attempt IT ran, not to the live one. Writing it would label the live attempt with the dead
// worker's result and lose the live attempt's own record, so the stale claim must be refused.
func TestOutboundWrite_StaleClaimCannotRecordAnOutcome(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	id := enqueueOutbound(t, repo, 3)

	first, _ := repo.ClaimDue(ctx, outboundT0, 10)
	if len(first) != 1 {
		t.Fatalf("first claim did not take the write")
	}
	if c, _ := repo.ClaimDue(ctx, outboundT0.Add(OutboundLease), 10); len(c) != 1 {
		t.Fatalf("the lease did not expire")
	}

	err := repo.RecordSuccess(ctx, id, first[0].Attempts)
	if err == nil || !strings.Contains(err.Error(), "stale claim") {
		t.Errorf("RecordSuccess from the overrun worker = %v, want a refusal", err)
	}
	err = repo.RecordFailure(ctx, id, "boom", outboundT0, first[0].Attempts)
	if err == nil || !strings.Contains(err.Error(), "stale claim") {
		t.Errorf("RecordFailure from the overrun worker = %v, want a refusal", err)
	}
	trail, _ := repo.Attempts(ctx, id)
	if len(trail) != 1 || trail[0].Outcome != AttemptFailed || !strings.Contains(trail[0].Error, "lease expired") {
		t.Errorf("trail = %+v; the refused writes must leave only the reclaim row", trail)
	}
	if got, _ := repo.GetByID(ctx, id); got.Status != OutboundInFlight {
		t.Errorf("status = %s; the stale write changed the live claim", got.Status)
	}
}

// The dead-letter notifier is how an operator surface learns of a stuck write without polling. It
// must fire once, at the limit and not before, and it must carry the row as the final attempt left
// it: the last error and the final attempt count are what the operator acts on.
func TestOutboundWrite_DeadLetterNotifierReportsFinalState(t *testing.T) {
	repo := NewOutboundWriteRepository(openTestStore(t))
	ctx := context.Background()
	var seen []OutboundWrite
	repo.OnDeadLetter = func(w OutboundWrite) { seen = append(seen, w) }
	id := enqueueOutbound(t, repo, 2)

	now := outboundT0
	if _, err := repo.Drain(ctx, now, 10, failingTarget("first")); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Fatalf("notifier fired on a retry, before the attempt limit: %+v", seen)
	}
	if _, err := repo.Drain(ctx, now.Add(time.Hour), 10, failingTarget("gone")); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("notifier fired %d times at the attempt limit, want 1", len(seen))
	}
	if seen[0].ID != id || seen[0].Status != OutboundDeadLetter || seen[0].Attempts != 2 || seen[0].LastError != "gone" {
		t.Errorf("notified with %+v, want %q dead_letter attempts=2 last_error=gone", seen[0], id)
	}
}
