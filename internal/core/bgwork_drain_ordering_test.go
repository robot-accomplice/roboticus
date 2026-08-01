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
	w := NewBackgroundWorkerWithContext(parent, 4)

	var ran atomic.Int64
	// Cancel the parent the way Stop() does, BEFORE any drain.
	cancelParent()
	time.Sleep(0) // yield; any worker that exits on parent cancel has done so by the drain below

	for i := 0; i < 8; i++ {
		w.Submit("post-turn", func(context.Context) { ran.Add(1) })
	}
	w.Drain(2 * time.Second)

	if got := ran.Load(); got != 8 {
		t.Errorf("BLOCKER (data loss): %d of 8 tasks ran after the parent context was "+
			"cancelled. Drain is documented to run in-flight work to completion, so a task "+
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
	time.Sleep(50 * time.Millisecond)
	if ran.Load() != 0 {
		t.Error("a task submitted AFTER Drain ran; Drain must cancel second so no new work is accepted")
	}
}
