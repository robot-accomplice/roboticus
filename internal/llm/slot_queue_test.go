package llm

import (
	"context"
	"testing"
	"time"
)

func TestAcquireProviderSlot_TracksQueuePositionAndWait(t *testing.T) {
	prov := &Provider{Name: "test-local-single-slot-queue", MaxConcurrency: 1}
	client := &Client{provider: prov}

	release1, err := client.acquireProviderSlot(context.Background())
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	st := getProviderSlotState(prov.Name, prov.MaxConcurrency)
	if st.inFlight.Load() != 1 || st.waiting.Load() != 0 {
		t.Fatalf("stats after first acquire = (%d, %d), want (1, 0)", st.inFlight.Load(), st.waiting.Load())
	}

	ctx2, tracker2 := WithQueueWaitTracker(context.Background())
	acquired2 := make(chan func(), 1)
	errCh := make(chan error, 1)
	go func() {
		rel, err := client.acquireProviderSlot(ctx2)
		if err != nil {
			errCh <- err
			return
		}
		acquired2 <- rel
	}()

	// Wait until caller 2 enters the queue.
	deadline := time.Now().Add(2 * time.Second)
	for {
		q, ahead, name := tracker2.Snapshot()
		if q {
			if ahead != 1 || name != prov.Name {
				t.Fatalf("snapshot = (queued=%v, ahead=%d, prov=%q), want (true, 1, %q)", q, ahead, name, prov.Name)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for second caller to enter queue")
		}
		time.Sleep(5 * time.Millisecond)
	}

	time.Sleep(25 * time.Millisecond)
	release1()

	select {
	case err := <-errCh:
		t.Fatalf("second acquire failed: %v", err)
	case release2 := <-acquired2:
		defer release2()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for second caller to acquire slot")
	}

	if q, _, _ := tracker2.Snapshot(); q {
		t.Fatal("expected tracker2.Snapshot() queued=false after acquisition")
	}
	if tracker2.TotalWait() < 20*time.Millisecond {
		t.Fatalf("expected recorded queue wait >= 20ms, got %v", tracker2.TotalWait())
	}
}
