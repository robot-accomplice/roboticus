package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// The stall watchdog replaces the old fixed TOTAL deadline (which killed healthy large
// downloads mid-stream). It must cancel a download that makes NO progress for the stall
// window, so a truly stuck fetch is still reaped.
func TestRunDownloadStallWatchdog_CancelsOnStall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var last atomic.Int64
	last.Store(time.Now().Add(-time.Hour).UnixNano()) // last progress long ago = stalled

	stalled := false
	runDownloadStallWatchdog(ctx, cancel, &last, 20*time.Millisecond, 5*time.Millisecond, func() { stalled = true })

	if !stalled {
		t.Fatal("watchdog must signal onStall for a download making no progress")
	}
	if ctx.Err() == nil {
		t.Fatal("watchdog must cancel the download context on stall")
	}
}

// And it must NOT leak: when the download finishes (dlCtx canceled), the watchdog returns
// promptly and never fires onStall (a healthy completion is not a stall).
func TestRunDownloadStallWatchdog_ExitsWhenDownloadFinishes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	cancel() // download finished

	done := make(chan struct{})
	go func() {
		runDownloadStallWatchdog(ctx, cancel, &last, time.Hour, time.Millisecond, func() {
			t.Error("onStall must not fire when the download finished cleanly")
		})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog leaked: did not exit when the download context was canceled")
	}
}
