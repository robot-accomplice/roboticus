package core

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/events"

	"github.com/stretchr/testify/require"
)

// slowReloader models a subsystem whose config apply takes real time. Every
// real one does, and the file-level revert that follows a rejection certainly
// does.
type slowReloader struct {
	entered  chan struct{}
	release  chan struct{}
	finished atomic.Bool
	seen     atomic.Bool
}

func (s *slowReloader) OwnedConfigFields() []string { return []string{"agent.log_level"} }

func (s *slowReloader) ApplyConfig(context.Context, *Config, *Config) error {
	// The initial load must not block, or Load itself would stall; only the
	// reload the test triggers is held.
	if s.seen.CompareAndSwap(false, true) {
		return nil
	}
	select {
	case s.entered <- struct{}{}:
	default:
	}
	// Blocks until the test releases it, and deliberately ignores ctx: the point
	// is work already committed to finishing. A half-written config file cannot
	// be un-written by a cancellation, only waited for. The test controls the
	// release so the ordering is observed rather than timed.
	<-s.release
	s.finished.Store(true)
	return nil
}

// TestConfigWatcher_StopWaitsForAnInFlightReload pins the ownership property the
// poll goroutine lacked: an owner must be able to WAIT for it, not merely ask it
// to go away.
//
// A rejected reload has two halves -- the in-memory rollback, and the
// file-level revert that writes the last-good config back over the rejected one
// (ConfigLifecycle.applyParsed, step 7). Context cancellation waits for neither.
// The cost is concrete at both ends: a daemon can exit part-way through that
// write, and a test can return while the loop is still writing into the
// directory the harness is removing. The latter is how this surfaced -- a 21KB
// config reappeared inside a t.TempDir() mid-RemoveAll and internal/core went
// red under -race with "directory not empty".
//
// Cancelling would satisfy a "no further applies eventually" assertion, so that
// is not what is asserted here. What only draining can give is that the apply is
// FINISHED when Stop returns.
func TestConfigWatcher_StopWaitsForAnInFlightReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "test-agent")

	w := NewConfigWatcher(cfgPath, events.NewHub())
	w.PollInterval(10 * time.Millisecond)

	reloader := &slowReloader{entered: make(chan struct{}, 1), release: make(chan struct{})}
	w.Register("slow", reloader)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, w.Load(ctx))

	// Put a reload in flight, then stop on top of it.
	writeTestConfig(t, cfgPath, "test-agent-2")
	select {
	case <-reloader.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the poll loop never started a reload; there is nothing to drain")
	}

	stopped := make(chan struct{})
	go func() {
		w.Stop()
		close(stopped)
	}()

	// The assertion is the WAIT: while the reload is held, Stop must not return.
	// Cancelling alone would satisfy "no further applies eventually", so that is
	// deliberately not what is measured.
	require.Never(t, func() bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	}, 300*time.Millisecond, 20*time.Millisecond,
		"Stop returned while a reload was still in flight; an owner that can only signal, "+
			"never wait, cannot tell a finished config revert from one still writing")

	close(reloader.release)
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop never returned after the reload completed")
	}
	require.True(t, reloader.finished.Load(), "the drained reload did not complete")
}

// TestConfigWatcher_StopIsSafeUnstartedAndRepeatable keeps Stop callable from a
// shutdown path unconditionally, which is how the daemon calls it: a watcher
// that never started, or one already stopped, must not panic or block.
func TestConfigWatcher_StopIsSafeUnstartedAndRepeatable(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "roboticus.toml")
	writeTestConfig(t, cfgPath, "test-agent")

	w := NewConfigWatcher(cfgPath, events.NewHub())
	w.Stop() // never started

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, w.Load(ctx))

	w.Stop()
	w.Stop() // already stopped
}
