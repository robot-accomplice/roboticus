package mechanic

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// stuckDomain stands in for the workspace domain on 2026-12-08: its vault sat on an iCloud-synced
// Desktop, open() on the vault root never returned, and `roboticus mechanic check` printed three lines
// and then hung for hours. The daemon's maintenance heartbeat runs the same domain synchronously, so
// the same hang can stop that loop too. A blocked syscall ignores ctx, so the domain here ignores it.
type stuckDomain struct {
	name    string
	release chan struct{}
	started chan struct{}
}

func (d *stuckDomain) Name() string   { return d.name }
func (d *stuckDomain) Tier() RiskTier { return TierProposeOnly }
func (d *stuckDomain) Repair(context.Context, bool) (DomainReport, error) {
	d.started <- struct{}{}
	<-d.release
	return DomainReport{Domain: d.name}, nil
}

func withDomainDeadline(t *testing.T, d time.Duration) {
	t.Helper()
	prev := domainDeadline
	domainDeadline = d
	t.Cleanup(func() { domainDeadline = prev })
}

// A domain that never returns must not hang the pass: it is reported as an error that names it,
// within the deadline.
func TestRunDomainBounded_StuckDomainIsReportedNotWaitedOn(t *testing.T) {
	withDomainDeadline(t, 50*time.Millisecond)
	d := &stuckDomain{name: "stuck-a", release: make(chan struct{}), started: make(chan struct{}, 2)}
	t.Cleanup(func() { close(d.release) })

	start := time.Now()
	rep := runDomainBounded(context.Background(), d, false, nil, nil)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("runDomainBounded waited %s on a stuck domain", elapsed)
	}
	if rep.Err == nil || !strings.Contains(rep.Err.Error(), "stuck-a") {
		t.Fatalf("Err = %v, want an error naming the stuck domain", rep.Err)
	}
}

// The heartbeat runs every minute. If each tick started the domain again, each stuck run would
// hold one more OS thread in open() until the process ran out of threads. A domain whose earlier
// run has not returned is not started again.
func TestRunDomainBounded_DoesNotRestartADomainStillStuck(t *testing.T) {
	withDomainDeadline(t, 50*time.Millisecond)
	d := &stuckDomain{name: "stuck-b", release: make(chan struct{}), started: make(chan struct{}, 2)}

	_ = runDomainBounded(context.Background(), d, false, nil, nil)
	<-d.started
	rep := runDomainBounded(context.Background(), d, false, nil, nil)
	select {
	case <-d.started:
		t.Fatal("the domain was started again while its earlier run was still stuck")
	default:
	}
	if rep.Err == nil || !strings.Contains(rep.Err.Error(), "earlier run") {
		t.Fatalf("Err = %v, want an error saying the earlier run has not finished", rep.Err)
	}

	// Once the stuck run returns, the domain runs again.
	close(d.release)
	require.Eventually(t, func() bool {
		_, busy := domainsStuck.Load(d.name)
		return !busy
	}, time.Second, 5*time.Millisecond)
	if rep := runDomainBounded(context.Background(), d, false, nil, nil); rep.Err != nil {
		t.Fatalf("after the stuck run returned, Err = %v, want the domain to run", rep.Err)
	}
}

// Two heartbeats can run one domain at the same time. Only a run past its deadline marks the
// domain, so two healthy, overlapping runs both complete.
func TestRunDomainBounded_OverlappingHealthyRunsBothComplete(t *testing.T) {
	d := &stuckDomain{name: "overlap", release: make(chan struct{}), started: make(chan struct{}, 2)}
	results := make(chan DomainReport, 2)
	for range 2 {
		go func() { results <- runDomainBounded(context.Background(), d, false, nil, nil) }()
	}
	<-d.started
	<-d.started // both runs are inside the domain at once
	close(d.release)
	for range 2 {
		if rep := <-results; rep.Err != nil {
			t.Fatalf("an overlapping healthy run failed: %v", rep.Err)
		}
	}
}
