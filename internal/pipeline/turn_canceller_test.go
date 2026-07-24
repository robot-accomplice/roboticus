package pipeline

import (
	"sync"
	"sync/atomic"
	"testing"
)

// A registered turn is cancelled by id: Cancel invokes the stored CancelFunc and reports that it
// found one. This is the whole point of the registry, cancelling a turn from outside the goroutine
// that runs it, so the invocation is what the test pins, not merely the bookkeeping.
func TestTurnCanceller_RegisterThenCancelInvokesTheFunc(t *testing.T) {
	c := NewTurnCanceller()
	var called atomic.Bool
	c.Register("turn-1", func() { called.Store(true) })

	if !c.Cancel("turn-1") {
		t.Fatal("Cancel must report true for a registered turn")
	}
	if !called.Load() {
		t.Fatal("Cancel must invoke the registered CancelFunc")
	}
}

// Cancel on an id that was never registered is a no-op that reports false. It must not panic on the
// nil map entry: a barge-in can race a turn that already finalized and cleared itself.
func TestTurnCanceller_CancelUnknownIDIsFalseNotPanic(t *testing.T) {
	c := NewTurnCanceller()
	if c.Cancel("never-registered") {
		t.Fatal("Cancel on an unknown id must report false")
	}
}

// Clear removes the entry so a later Cancel finds nothing and does not double-invoke a CancelFunc
// whose turn has already ended. finalizeTurn clears at turn end; a barge-in that arrives afterward
// must be a no-op, not a second cancel of a reused context.
func TestTurnCanceller_ClearMakesALaterCancelANoOp(t *testing.T) {
	c := NewTurnCanceller()
	var called atomic.Bool
	c.Register("turn-1", func() { called.Store(true) })
	c.Clear("turn-1")

	if c.Cancel("turn-1") {
		t.Fatal("Cancel after Clear must report false")
	}
	if called.Load() {
		t.Fatal("a cleared CancelFunc must not be invoked")
	}
}

// The CancelFunc must run OUTSIDE the registry mutex: a CancelFunc that itself touches the registry
// (a run clearing its own entry as it unwinds) would deadlock if Cancel held the lock across the
// call. Registering from inside the invoked func proves the lock is already released.
func TestTurnCanceller_CancelRunsFuncOutsideTheLock(t *testing.T) {
	c := NewTurnCanceller()
	done := make(chan struct{})
	c.Register("turn-1", func() {
		// If Cancel still held the mutex, this re-entrant Register would deadlock.
		c.Register("turn-2", func() {})
		close(done)
	})

	c.Cancel("turn-1")
	<-done
	if !c.Cancel("turn-2") {
		t.Fatal("the re-entrant Register from inside the CancelFunc must have taken effect")
	}
}

// Concurrent Register/Cancel/Clear must be race-free. Run under -race: an unguarded map would trip
// the detector or panic on a concurrent write.
func TestTurnCanceller_ConcurrentAccessIsRaceFree(t *testing.T) {
	c := NewTurnCanceller()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		id := "turn-" + string(rune('a'+i%26))
		wg.Add(3)
		go func() { defer wg.Done(); c.Register(id, func() {}) }()
		go func() { defer wg.Done(); c.Cancel(id) }()
		go func() { defer wg.Done(); c.Clear(id) }()
	}
	wg.Wait()
	// A final deterministic round proves the registry still functions after the storm.
	var called atomic.Bool
	c.Register("final", func() { called.Store(true) })
	if !c.Cancel("final") || !called.Load() {
		t.Fatal("the registry must still register and cancel after concurrent access")
	}
}
