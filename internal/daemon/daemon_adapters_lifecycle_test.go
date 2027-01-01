// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"roboticus/internal/core"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Daemon lifecycle
// ---------------------------------------------------------------------------

func TestDaemon_StartAndStop(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/lifecycle.db"
	cfg.Server.Port = 0 // use default

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	// Start launches goroutines.
	err = d.Start(nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	// Give goroutines a moment to initialize.
	time.Sleep(100 * time.Millisecond)

	// Stop should cleanly shut down.
	err = d.Stop(nil)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestDaemon_Router(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/router.db"

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer func() { _ = d.Stop(nil) }()

	r := d.Router()
	if r == nil {
		t.Error("Router() should not return nil")
	}
}

func TestDaemon_StopTimeout(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/timeout.db"

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	// Simulate a stuck goroutine by adding to wg without decrementing.
	d.wg.Add(1)
	// Stop skips the store close after a drain timeout (KOP-440), so the test closes it. On
	// Windows an open database file makes the TempDir cleanup fail. This cleanup is registered
	// after t.TempDir, so it runs first.
	t.Cleanup(func() {
		d.wg.Done()
		_ = d.store.Close()
	})

	// Set up a cancel func so Stop tries to cancel.
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	_ = ctx

	// Stop should still return (via timeout) even though wg never reaches 0. The drain deadline is
	// shutdownDrainTimeout (coordinated with the listen barge-in quiesce budget), so the outer bound is
	// derived from that constant plus slack for the subsequent background-worker and error-bus drains,
	// rather than a bare literal that silently breaks when the drain budget changes.
	done := make(chan error, 1)
	go func() {
		done <- d.Stop(nil)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stop returned error: %v", err)
		}
	case <-time.After(shutdownDrainTimeout + 10*time.Second):
		t.Fatal("stop should have returned within timeout")
	}
}

func TestDaemon_NewWithCustomPort(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/port.db"
	cfg.Server.Port = 18888
	cfg.Server.Bind = "127.0.0.1"

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer func() { _ = d.Stop(nil) }()

	if d.cfg.Server.Port != 18888 {
		t.Errorf("port = %d", d.cfg.Server.Port)
	}
	if d.cfg.Server.Bind != "127.0.0.1" {
		t.Errorf("bind = %s", d.cfg.Server.Bind)
	}
}

// ---------------------------------------------------------------------------
// ServiceConfig
// ---------------------------------------------------------------------------

func TestServiceConfig_Fields(t *testing.T) {
	cfg := ServiceConfig()
	if cfg.Name != "roboticus" {
		t.Errorf("name = %q", cfg.Name)
	}
	if cfg.DisplayName == "" {
		t.Error("display name empty")
	}
	if cfg.Description == "" {
		t.Error("description empty")
	}
}
