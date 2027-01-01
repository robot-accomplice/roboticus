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

// countingAdapter hands out a message on every Recv and counts the calls. A real adapter's Recv
// takes the message off the wire (Telegram advances its update offset, a queue acks), so a message
// it returns during shutdown exists nowhere else.
type countingAdapter struct {
	name  string
	calls atomic.Int32
}

func (a *countingAdapter) PlatformName() string { return a.name }
func (a *countingAdapter) Recv(context.Context) (*channel.InboundMessage, error) {
	a.calls.Add(1)
	return &channel.InboundMessage{ID: "m", Platform: a.name, Content: "hello"}, nil
}
func (a *countingAdapter) Send(context.Context, channel.OutboundMessage) error { return nil }

// Once shutdown begins, the inbound loops stop taking messages off the wire.
//
// Stop drains the background worker BEFORE it cancels the runtime context (so a config write-back
// cannot be cut in half), and the pollers exited only on ctx.Done. For up to bgWorkerDrainTimeout
// they kept calling Recv, and the worker, already draining, dropped every message they submitted
// with a DEBUG log: a silent loss of messages that the provider had already handed over. Found by the
// v1.7.0 premortem (DOMAIN station, regression from the v1.6.0 drain-order fix). A message left on
// the wire is delivered on the next start; one taken off it during shutdown was lost.
func TestInboundLoops_StopReceivingOnceShutdownBegins(t *testing.T) {
	for name, run := range map[string]func(d *Daemon, ctx context.Context){
		"per-channel poller": func(d *Daemon, ctx context.Context) { d.runChannelPoller(ctx, "fake", time.Millisecond) },
		"router listener":    func(d *Daemon, ctx context.Context) { d.runChannelListener(ctx) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			adapter := &countingAdapter{name: "fake"}
			router := channel.NewRouter(nil)
			router.Register(adapter)
			d := &Daemon{router: router, bgWorker: core.NewBackgroundWorkerWithContext(ctx, 4)}
			d.stopping.Store(true)

			done := make(chan struct{})
			go func() { run(d, ctx); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				cancel()
				<-done
				t.Fatal("the inbound loop kept running after shutdown began; it must return on its next tick")
			}
			if n := adapter.calls.Load(); n != 0 {
				t.Fatalf("Recv was called %d time(s) after shutdown began; each call can take a message off the wire that the draining worker then drops", n)
			}
		})
	}
}
