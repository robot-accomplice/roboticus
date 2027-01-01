// Code organization: part of package daemon, split by responsibility to honor the ~500-line cap.
package daemon

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// blockingMailAdapter is an email adapter whose mail poller runs until its context is cancelled,
// which is what the real one does (internal/mail/service.go's StartPoller is a ticker loop that
// returns only on ctx.Done).
type blockingMailAdapter struct {
	started chan struct{}
	running atomic.Bool
}

func (a *blockingMailAdapter) PlatformName() string { return "email" }
func (a *blockingMailAdapter) Recv(context.Context) (*channel.InboundMessage, error) {
	return nil, nil
}
func (a *blockingMailAdapter) Send(context.Context, channel.OutboundMessage) error { return nil }

func (a *blockingMailAdapter) StartMailPoller(ctx context.Context) error {
	a.running.Store(true)
	close(a.started)
	<-ctx.Done()
	a.running.Store(false)
	return ctx.Err()
}

// TestMailPoller_DoesNotPinTheBackgroundWorkerDrain pins WHERE a long-lived loop lives.
//
// bgWorker.Submit counts its task into a WaitGroup that Drain blocks on, and cancels the worker
// context only AFTER that wait returns. A task that returns only on cancellation therefore makes
// the drain's completion signal unreachable: it can never finish early, so every graceful shutdown
// of a mail-enabled install burned the full bgWorkerDrainTimeout and logged "background worker
// drain timed out" -- a WARN whose documented meaning is that queued work, possibly an inbound
// message already taken off the wire, was discarded.
//
// Two costs, and the second is the one that bites. Shutdown is slow, and the warning that exists to
// report real data loss fires on every clean stop, so the one time it means something nobody looks.
//
// The sibling guard (TestStopBackgroundWork_DrainsBeforeCancelling) submits eight
// instantly-returning closures, so it pins the drain ORDERING but can never observe the workload
// that voids it. This one runs the production shape: a poller that outlives the drain window.
func TestMailPoller_DoesNotPinTheBackgroundWorkerDrain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	adapter := &blockingMailAdapter{started: make(chan struct{})}
	router := channel.NewRouter(nil)
	router.Register(adapter)

	d := &Daemon{
		cancel:   cancel,
		router:   router,
		bgWorker: core.NewBackgroundWorkerWithContext(ctx, 4),
	}

	go d.runEmailPoller(ctx)

	select {
	case <-adapter.started:
	case <-time.After(5 * time.Second):
		t.Fatal("mail poller never started")
	}

	start := time.Now()
	d.stopBackgroundWork()
	elapsed := time.Since(start)

	// Generous margin: the assertion is about which WaitGroup holds the loop, not about
	// scheduling precision. Pinned to the worker's WaitGroup this takes the full timeout; on the
	// daemon's it returns as fast as the drain of actual queued work.
	if elapsed >= bgWorkerDrainTimeout {
		t.Errorf("shutdown took %v against a %v drain budget: the mail poller is holding the "+
			"background worker's WaitGroup, so Drain can never complete early and the "+
			"'drain timed out' warning -- which means inbound work was DISCARDED -- fires on "+
			"every clean stop. A loop that ends only on cancellation belongs on the daemon's "+
			"own WaitGroup, not in the bounded task worker", elapsed, bgWorkerDrainTimeout)
	}

	// The loop must still be cancellable: shutting down for real has to stop it.
	d.wg.Wait()
	if adapter.running.Load() {
		t.Error("the mail poller outlived the daemon's shutdown")
	}
}
