package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"roboticus/internal/core"
)

// Quiescing stops every RUNNING bundled llama-server sidecar (embedder + chat)
// and records which ones it stopped, so resume relaunches exactly those. This is
// what frees embedder/bin/libomp140.x86_64.dll on Windows so `upgrade all` can
// replace it without a manual daemon stop.
func TestQuiesceBundledSidecarsStopsRunningAndRecordsThem(t *testing.T) {
	d := &Daemon{}
	d.runtimeCtx = context.Background()

	embStopped, chatStopped := false, false
	embDone, chatDone := make(chan struct{}), make(chan struct{})
	close(embDone) // simulate each sidecar exiting promptly on cancel
	close(chatDone)
	d.embedderSidecarStop = func() { embStopped = true }
	d.embedderSidecarDone = embDone
	d.chatSidecarStop = func() { chatStopped = true }
	d.chatSidecarDone = chatDone

	rec := d.QuiesceBundledSidecars(context.Background())

	if !embStopped || !chatStopped {
		t.Fatalf("quiesce must stop both running sidecars; embedder=%v chat=%v", embStopped, chatStopped)
	}
	if !rec.embedder || !rec.chat {
		t.Fatalf("record must note both were running so resume restores them; got %+v", rec)
	}
	if d.embedderSidecarStop != nil || d.embedderSidecarDone != nil {
		t.Error("embedder stop/done must be cleared after quiesce")
	}
	if d.chatSidecarStop != nil || d.chatSidecarDone != nil {
		t.Error("chat stop/done must be cleared after quiesce")
	}
}

// A sidecar that is not running (nil stop) must not be recorded, so resume does
// not spuriously launch a host the operator had disabled.
func TestQuiesceBundledSidecarsSkipsStoppedSidecars(t *testing.T) {
	d := &Daemon{}
	d.runtimeCtx = context.Background()

	// Only the embedder is running; chat host is off (nil stop).
	embStopped := false
	embDone := make(chan struct{})
	close(embDone)
	d.embedderSidecarStop = func() { embStopped = true }
	d.embedderSidecarDone = embDone

	rec := d.QuiesceBundledSidecars(context.Background())

	if !embStopped {
		t.Fatal("running embedder sidecar must be stopped")
	}
	if !rec.embedder {
		t.Error("record must note the embedder was running")
	}
	if rec.chat {
		t.Error("record must NOT note chat: it was not running")
	}
}

// Quiesce must WAIT for each stopped sidecar to fully exit before returning, so
// the caller can safely overwrite the files the process had mapped (the DLL).
// Proven deterministically: embedderSidecarDone is unbuffered, so the test's send
// completes only once quiesce is actually blocked receiving on it — no timing.
func TestQuiesceBundledSidecarsWaitsForExit(t *testing.T) {
	d := &Daemon{}
	d.runtimeCtx = context.Background()

	embDone := make(chan struct{}) // unbuffered: a send needs quiesce to be receiving
	d.embedderSidecarStop = func() {}
	d.embedderSidecarDone = embDone

	returned := make(chan struct{})
	go func() {
		d.QuiesceBundledSidecars(context.Background())
		close(returned)
	}()

	// This send blocks until quiesce reaches its wait on embDone. If quiesce did not wait, the send
	// has no receiver and the test hangs -- which IS a failure, but one that surfaces as a package
	// timeout minutes later with no name attached. A bounded select turns the same defect into a
	// named failure on the right test.
	select {
	case embDone <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("QuiesceBundledSidecars never reached its wait on the embedder's done channel: it returns before the sidecar has exited, so shutdown races the process teardown")
	}

	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("QuiesceBundledSidecars did not return after the sidecar signalled exit: shutdown hangs")
	}
}

// Resume must relaunch exactly the sidecars the quiesce recorded, and no others,
// so an upgrade restores what it interrupted without spuriously starting a host
// the operator had disabled. The launched goroutine is short-circuited by a
// pre-cancelled context, so no GGUF network I/O happens.
func TestResumeBundledSidecarsOnlyRelaunchesRecorded(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "embedder", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	if err := os.WriteFile(filepath.Join(binDir, binName), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db") // makes InstanceDir == dir
	cfg.Memory.EmbeddingEngine = "bundled"

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // launched sidecar goroutine returns before any provisioning I/O

	d := &Daemon{cfg: cfg, runtimeCtx: ctx}
	d.ResumeBundledSidecars(sidecarQuiesceRecord{embedder: true, chat: false})

	d.embedderSidecarMu.Lock()
	embStop := d.embedderSidecarStop
	d.embedderSidecarMu.Unlock()
	if embStop == nil {
		t.Error("resume must relaunch the recorded embedder sidecar (stop should be tracked)")
	}

	d.chatSidecarMu.Lock()
	chatStop := d.chatSidecarStop
	d.chatSidecarMu.Unlock()
	if chatStop != nil {
		t.Error("resume must NOT launch the chat sidecar: it was not in the record")
	}

	d.wg.Wait() // reap the fast-exiting embedder goroutine
}

// ResumeForUpgrade must NOT relaunch a sidecar once the daemon is shutting down:
// launching does wg.Add, which panics if it races the shutdown's wg.Wait. The
// auto-resume timer can fire at any moment, so this guard is load-bearing. With a
// valid bundled config + binary it WOULD launch — proving the guard, not a
// missing precondition, is what suppresses the relaunch.
func TestResumeForUpgradeDoesNotRelaunchWhileStopping(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "embedder", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	if err := os.WriteFile(filepath.Join(binDir, binName), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db")
	cfg.Memory.EmbeddingEngine = "bundled"

	d := &Daemon{cfg: cfg, runtimeCtx: context.Background()}
	d.stopping.Store(true) // daemon is past the shutdown barrier
	d.quiesceRec = sidecarQuiesceRecord{embedder: true}

	d.ResumeForUpgrade()

	d.embedderSidecarMu.Lock()
	relaunched := d.embedderSidecarStop != nil
	d.embedderSidecarMu.Unlock()
	if relaunched {
		t.Fatal("ResumeForUpgrade must not relaunch a sidecar during shutdown (would wg.Add after wg.Wait)")
	}
	d.wg.Wait() // nothing should have been added
}

// QuiesceForUpgrade must arm the auto-resume safety timer (so a crashed upgrade
// can't strand the sidecars down forever), and ResumeForUpgrade must cancel it.
func TestQuiesceForUpgradeArmsAutoResumeAndResumeCancelsIt(t *testing.T) {
	d := &Daemon{}
	d.runtimeCtx = context.Background()

	// Nothing is running: the record is empty, but the safety timer is still armed
	// so the quiesced state is always eventually undone.
	rec := d.QuiesceForUpgrade(context.Background())
	if rec.embedder || rec.chat {
		t.Fatalf("nothing was running; record should be empty, got %+v", rec)
	}
	d.quiesceMu.Lock()
	armed := d.quiesceTimer != nil
	d.quiesceMu.Unlock()
	if !armed {
		t.Fatal("QuiesceForUpgrade must arm the auto-resume safety timer")
	}

	d.ResumeForUpgrade()
	d.quiesceMu.Lock()
	stillArmed := d.quiesceTimer != nil
	d.quiesceMu.Unlock()
	if stillArmed {
		t.Fatal("ResumeForUpgrade must cancel the auto-resume safety timer")
	}
}
