package daemon

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestStartWalletPollerLoopUsesWaitGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	started := make(chan struct{})
	startWalletPollerLoop(ctx, time.Hour, &wg, func(ctx context.Context) {
		close(started)
		<-ctx.Done()
	})

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("poller loop did not start")
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("waitgroup completed before poller context was cancelled")
	default:
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("waitgroup did not complete after poller context cancellation")
	}
}
