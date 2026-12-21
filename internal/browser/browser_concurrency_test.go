package browser

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// serialStubBackend records the max number of Execute calls in flight at once. actionMu
// must keep that at 1: the native CDP path reads the shared b.session without mu, so it is
// safe ONLY because actionMu serializes whole actions (the fix for the F-1 data race).
type serialStubBackend struct {
	inFlight atomic.Int32
	maxSeen  atomic.Int32
	calls    atomic.Int64
}

func (s *serialStubBackend) Execute(_ context.Context, action *BrowserAction) ActionResult {
	n := s.inFlight.Add(1)
	for {
		m := s.maxSeen.Load()
		if n <= m || s.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	s.calls.Add(1)
	// Hold the "action" briefly so any missing serialization would overlap here.
	time.Sleep(50 * time.Microsecond)
	s.inFlight.Add(-1)
	return ActionResult{Action: action.Kind, Success: true}
}

func (s *serialStubBackend) Name() string      { return "serial-stub" }
func (s *serialStubBackend) IsAvailable() bool { return true }

// TestBrowser_ConcurrentExecuteIsSerialized runs many concurrent Execute calls interleaved
// with Start/Stop/IsRunning/Status. Run under -race, it exercises the actionMu single-active-
// holder lock and the setState/reader field synchronization. It asserts that no two actions
// ever run concurrently — the invariant that lets executeAction touch the shared CDP session
// safely without holding mu across the CDP round-trip.
func TestBrowser_ConcurrentExecuteIsSerialized(t *testing.T) {
	stub := &serialStubBackend{}
	b := NewBrowser(BrowserConfig{Backend: "serial-stub"})
	b.backend = stub
	b.setState(true, nil, "")

	const workers = 32
	const iters = 40
	var wg sync.WaitGroup

	// Executors.
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				_ = b.Execute(context.Background(), &BrowserAction{Kind: ActionReadPage})
			}
		}()
	}
	// Concurrent readers of the shared state fields.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iters*8; j++ {
				_ = b.IsRunning()
				_ = b.Status()
			}
		}()
	}
	// A lifecycle churner that flips running via the external-backend Stop/Start path.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < iters; j++ {
			_ = b.Stop()
			b.setState(true, nil, "")
		}
	}()

	wg.Wait()

	if maxLen := stub.maxSeen.Load(); maxLen > 1 {
		t.Fatalf("actions overlapped: max concurrent Execute = %d, want <= 1 (actionMu not serializing)", maxLen)
	}
	if stub.calls.Load() == 0 {
		t.Fatal("no Execute calls reached the backend; test exercised nothing")
	}
}
