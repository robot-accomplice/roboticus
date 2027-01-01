package daemon

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// TestBackgroundWorker_RootedInRuntimeContextIsCancellable pins that work submitted to the shared
// background worker is reachable by the daemon's own cancellation.
//
// THE DEFECT THIS CLOSES: bgWorker was built with core.NewBackgroundWorker(32), rooting it in
// context.Background(), while d.runtimeCtx/d.cancel were created later in Start(). The trees were
// disjoint, so every inbound chat turn and the mail poller -- the work that actually runs an LLM
// turn, calls tools, and writes to the store -- got NO cancellation signal from d.cancel(). The only
// signal was Drain(timeout), which by design waits for natural completion FIRST and cancels after,
// so an in-flight turn had zero notice for the whole timeout while Stop() went on to close the MCP
// connections and the database underneath it.
//
// The assertion is about reachability, not timing: cancelling the parent must be observable inside a
// submitted task. If someone reverts phaseInfra to the parentless constructor, this fails.
func TestBackgroundWorker_RootedInRuntimeContextIsCancellable(t *testing.T) {
	runtimeCtx, cancel := context.WithCancel(context.Background())
	w := core.NewBackgroundWorkerWithContext(runtimeCtx, 4)

	var sawCancel atomic.Bool
	started := make(chan struct{})
	done := make(chan struct{})

	w.Submit("inbound:test", func(bgCtx context.Context) {
		close(started)
		select {
		case <-bgCtx.Done():
			sawCancel.Store(true)
		case <-time.After(5 * time.Second):
			// Treated as a failure below: a task that never sees cancellation is the defect.
		}
		close(done)
	})

	<-started
	cancel() // the daemon's own shutdown signal

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("submitted task never returned after the runtime context was cancelled")
	}
	if !sawCancel.Load() {
		t.Fatal("cancelling the runtime context did not reach the submitted task: the worker is rooted in a disjoint context tree, so shutdown cannot signal an in-flight turn")
	}
}

// TestPhaseInfra_RootsBackgroundWorkerInTheRuntimeContext pins the WIRING, not just the capability.
// The test above proves NewBackgroundWorkerWithContext works; this proves the builder actually uses
// it, which is the part that regressed.
func TestPhaseInfra_RootsBackgroundWorkerInTheRuntimeContext(t *testing.T) {
	// phaseInfra opens the keystore. With no config it resolves to the default instance dir, so
	// without this the test opened the operator's real ~/.roboticus/keystore.enc and machine-id. That
	// was a silent read until the pre-rename keystore migration (fd1995e9) made it a re-encrypting
	// write, which the real-file guard stopped with a panic that also hid every later test here.
	testutil.SetHome(t, t.TempDir())
	b := &daemonBuilder{}
	b.phaseInfra()
	t.Cleanup(func() {
		if b.errBusCancel != nil {
			b.errBusCancel()
		}
	})

	if b.runtimeCtx == nil || b.runtimeCancel == nil {
		t.Fatal("phaseInfra did not create the runtime context; bgWorker cannot be rooted in it")
	}
	if b.bgWorker == nil {
		t.Fatal("phaseInfra did not build the background worker")
	}

	var sawCancel atomic.Bool
	started := make(chan struct{})
	done := make(chan struct{})
	b.bgWorker.Submit("inbound:wiring", func(bgCtx context.Context) {
		close(started)
		select {
		case <-bgCtx.Done():
			sawCancel.Store(true)
		case <-time.After(5 * time.Second):
		}
		close(done)
	})
	<-started
	b.runtimeCancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("task never returned after runtimeCancel")
	}
	if !sawCancel.Load() {
		t.Fatal("phaseInfra's worker is not rooted in the runtime context it created")
	}
}
