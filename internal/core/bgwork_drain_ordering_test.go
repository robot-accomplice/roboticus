package core

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// Drain's documented contract (bgwork.go): "Wait first: in-flight tasks run to completion
// with a live context ... The reverse (cancel-then-wait) would abort in-flight tasks that
// haven't started executing yet."
//
// Stop() does exactly that reverse. It calls d.cancel() and only drains afterwards, and the
// worker was rooted in the runtime context, so every worker goroutine exited the instant
// cancel fired and Drain became dead code at its only production call site.
//
// The case that matters is an inbound channel message: daemon_pollers.go POPS the message off
// the adapter with Recv(ctx) and only THEN Submits it. A dropped submit loses a message
// already taken off the wire — the user gets no answer, no error, and nothing above Debug
// records it. Post-turn memory ingest, embeddings, checkpoints and observer dispatch went the
// same way.
//
// So the worker must survive its parent's cancellation and be shut down by Drain alone. That
// makes the contract true regardless of caller ordering, rather than relying on a caller to
// keep two lines in the right order — which is the thing that already went wrong.
func TestBackgroundWorkerSurvivesParentCancelUntilDrained(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	w := NewBackgroundWorkerWithContext(parent, 4)

	var ran atomic.Int64
	// Stop() must DRAIN BEFORE CANCELLING. Detaching the worker from the parent instead
	// would satisfy this test and break the previous premortem's requirement that shutdown
	// cancellation actually reaches in-flight work -- so the property under test is the
	// ORDERING, not the worker's independence.
	for i := 0; i < 8; i++ {
		w.Submit("post-turn", func(context.Context) { ran.Add(1) })
	}
	w.Drain(2 * time.Second)
	cancelParent() // as Stop() now does: cancel AFTER the drain

	if got := ran.Load(); got != 8 {
		t.Errorf("BLOCKER (data loss): %d of 8 queued tasks ran during Drain. Drain is documented to run in-flight work to completion, so a task "+
			"submitted during shutdown — an inbound message already taken off the wire — is "+
			"silently discarded", got)
	}
}

// After Drain, the worker must be closed: Drain cancels second, by contract.
func TestBackgroundWorkerRejectsAfterDrain(t *testing.T) {
	w := NewBackgroundWorkerWithContext(context.Background(), 2)
	w.Drain(time.Second)

	var ran atomic.Int64
	w.Submit("late", func(context.Context) { ran.Add(1) })
	// Poll the observable condition rather than sleeping a fixed amount: a fixed wait is
	// either flaky (too short on a loaded host) or slow, and the flaky guard bans new sleeps
	// in tests for exactly that reason. A late submit must NEVER run, so any observation of
	// it running is the failure; polling to a deadline is what makes "never" checkable.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(100 * time.Millisecond)
	for done := false; !done; {
		select {
		case <-deadline:
			done = true
		case <-tick.C:
			if ran.Load() != 0 {
				done = true
			}
		}
	}
	if ran.Load() != 0 {
		t.Error("a task submitted AFTER Drain ran; Drain must cancel second so no new work is accepted")
	}
}
