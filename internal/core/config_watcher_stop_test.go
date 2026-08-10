package core

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/engine/events"

	"github.com/stretchr/testify/require"
)

// slowReloader models a subsystem whose config apply takes real time. Every
// real one does, and the file-level revert that follows a rejection certainly
// does.
type slowReloader struct {
	entered  chan struct{}
	hold     time.Duration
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
	// Deliberately ignores ctx. The point is work already committed to
	// finishing -- a half-written config file cannot be un-written by a
	// cancellation, it can only be waited for.
	time.Sleep(s.hold)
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

	reloader := &slowReloader{entered: make(chan struct{}, 1), hold: 500 * time.Millisecond}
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

	w.Stop()

	require.True(t, reloader.finished.Load(),
		"Stop returned while a reload was still in flight; an owner that can only signal, "+
			"never wait, cannot tell a finished config revert from one still writing")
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
