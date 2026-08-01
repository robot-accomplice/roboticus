package daemon

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/core"
)

// Stop() must DRAIN the background worker BEFORE cancelling the runtime context.
//
// Both premortems constrain this and only one ordering satisfies both:
//   - the earlier finding: shutdown cancellation MUST reach in-flight work, so the worker
//     stays rooted in the runtime context (bgworker_context_test.go pins that)
//   - v1.7.0's DOMAIN/INTEGRITY finding: cancelling first makes Drain dead code, because
//     every worker goroutine exits on ctx.Done and dropQueuedTasks discards the queue
//
// Detaching the worker from the runtime context satisfies the second and silently re-breaks
// the first. The repair is the ORDERING, which is a property of two lines in Stop() -- and a
// property held by line order is exactly the kind that gets undone by a later edit. This is
// the guard for it: without it, moving d.cancel() back above the drain passes every test in
// the repository.
//
// The cost of it being unguarded is not abstract. The poller POPS an inbound message off the
// adapter and only THEN submits it, so a dropped submit loses a message already taken off the
// wire: no answer, no error.
func TestStopBackgroundWork_DrainsBeforeCancelling(t *testing.T) {
	runtimeCtx, runtimeCancel := context.WithCancel(context.Background())
	d := &Daemon{
		cancel:   runtimeCancel,
		bgWorker: core.NewBackgroundWorkerWithContext(runtimeCtx, 4),
	}

	var ran atomic.Int64
	for i := 0; i < 8; i++ {
		d.bgWorker.Submit("inbound:test", func(context.Context) {
			time.Sleep(2 * time.Millisecond) // still queued/in-flight when Stop is called
			ran.Add(1)
		})
	}

	d.stopBackgroundWork()

	if got := ran.Load(); got != 8 {
		t.Errorf("BLOCKER (data loss): %d of 8 queued background tasks ran across shutdown. "+
			"stopBackgroundWork must drain BEFORE cancelling; cancelling first exits every worker "+
			"goroutine and discards the queue, including an inbound message the poller has "+
			"already taken off the wire", got)
	}
}
