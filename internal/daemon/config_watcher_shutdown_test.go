package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/events"
	"roboticus/internal/core"
)

// blockingReloader models a subsystem whose config apply takes real time --
// which every real one does, and which the file-level revert certainly does.
// It announces that it has started, holds, then records that it finished.
type blockingReloader struct {
	entered  chan struct{}
	release  chan struct{}
	finished atomic.Bool
	once     atomic.Bool
}

func (b *blockingReloader) OwnedConfigFields() []string { return []string{"agent.log_level"} }

func (b *blockingReloader) ApplyConfig(context.Context, *core.Config, *core.Config) error {
	// Only the reload triggered by the test body blocks; the initial load must
	// not, or Load itself would stall.
	if b.once.CompareAndSwap(false, true) {
		return nil
	}
	select {
	case b.entered <- struct{}{}:
	default:
	}
	// Blocks until the test releases it, and deliberately ignores ctx: the point
	// is work ALREADY committed to finishing, exactly like a half-written config
	// file. Cancellation cannot unmake it; only waiting can observe it.
	<-b.release
	b.finished.Store(true)
	return nil
}

func writeWatchedConfig(t *testing.T, path, name string) {
	t.Helper()
	body := "agent.name = \"" + name + "\"\nagent.id = \"test-id\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// TestStopBackgroundWork_DrainsTheConfigWatcher pins the daemon end of the
// watcher's ownership.
//
// The watcher was started with a bare `go pollLoop(ctx)` and shutdown only
// cancelled the runtime context, so nothing waited for it. That is not a tidy
// goroutine-hygiene point: a rejected reload writes the last-good config back
// over the rejected one, so a daemon that exits mid-reload can leave the
// operator's config file half-written and report a clean shutdown while doing
// it.
//
// Asserting through stopBackgroundWork rather than on ConfigWatcher.Stop
// directly is deliberate — the defect that can come back is the daemon
// forgetting to call it, which a core-package test cannot see.
func TestStopBackgroundWork_DrainsTheConfigWatcher(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeWatchedConfig(t, cfgPath, "test-agent")

	watcher := core.NewConfigWatcher(cfgPath, events.NewHub())
	watcher.PollInterval(10 * time.Millisecond)
	reloader := &blockingReloader{entered: make(chan struct{}, 1), release: make(chan struct{})}
	watcher.Register("blocking", reloader)

	runtimeCtx, runtimeCancel := context.WithCancel(context.Background())
	defer runtimeCancel()
	if err := watcher.Load(runtimeCtx); err != nil {
		t.Fatalf("load: %v", err)
	}

	d := &Daemon{cancel: runtimeCancel, configWatcher: watcher}

	// Put a reload IN FLIGHT, then shut down on top of it.
	writeWatchedConfig(t, cfgPath, "test-agent-2")
	select {
	case <-reloader.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("config watcher never started a reload; there is nothing to drain")
	}

	drained := make(chan struct{})
	go func() {
		d.stopBackgroundWork()
		close(drained)
	}()

	// The assertion is the WAIT. Cancelling the runtime context alone would let
	// this return immediately, which is exactly the defect.
	select {
	case <-drained:
		t.Fatal("stopBackgroundWork returned while a config reload was still in flight: " +
			"cancelling the runtime context does not wait for the apply, so the daemon can " +
			"exit part-way through the file-level revert and leave the operator's config " +
			"half-written while reporting a clean shutdown")
	case <-time.After(300 * time.Millisecond):
	}

	close(reloader.release)
	select {
	case <-drained:
	case <-time.After(10 * time.Second):
		t.Fatal("stopBackgroundWork never returned after the reload completed")
	}
	if !reloader.finished.Load() {
		t.Error("the drained reload did not complete")
	}
}
