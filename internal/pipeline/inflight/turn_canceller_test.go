package inflight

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
	token, ok := c.Register("turn-1", func() { called.Store(true) })
	if !ok {
		t.Fatal("Register must take an empty slot")
	}
	c.Clear("turn-1", token)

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

// A colliding, caller-suppliable turn id must not let a second registration hijack the first turn's
// cancel. The victim registers under an id; an attacker registers a DIFFERENT cancel under the SAME
// id (as would happen when an API caller submits a turn_id matching an in-flight turn). Register must
// refuse the second: Cancel(id) must still invoke the victim's cancel, never the attacker's, so a
// legitimate barge-in or operator stop reaches the real in-flight turn.
func TestTurnCanceller_CollidingIDCannotHijackTheLiveCancel(t *testing.T) {
	c := NewTurnCanceller()
	var victim, attacker atomic.Bool
	if _, ok := c.Register("turn-1", func() { victim.Store(true) }); !ok {
		t.Fatal("the first Register must take the empty slot")
	}
	if _, ok := c.Register("turn-1", func() { attacker.Store(true) }); ok {
		t.Fatal("Register must refuse to replace a live entry under a colliding id")
	}

	if !c.Cancel("turn-1") {
		t.Fatal("Cancel must still find the live entry")
	}
	if !victim.Load() {
		t.Fatal("Cancel must invoke the original (victim) cancel, not the colliding registration's")
	}
	if attacker.Load() {
		t.Fatal("the colliding registration's cancel must never be reachable by the shared id")
	}
}

// A colliding turn that failed to take the slot must not be able to blank the live owner's entry via
// Clear. The attacker's Clear carries token 0 (Register reported false), which clears nothing, so the
// victim's cancel stays reachable until the victim itself clears with its own token. Without token
// scoping the attacker's finalizeTurn would delete the victim's entry and a later barge-in would find
// nothing to cancel.
func TestTurnCanceller_CollidingClearCannotBlankTheLiveOwner(t *testing.T) {
	c := NewTurnCanceller()
	var victim atomic.Bool
	victimToken, ok := c.Register("turn-1", func() { victim.Store(true) })
	if !ok {
		t.Fatal("the first Register must take the empty slot")
	}
	attackerToken, ok := c.Register("turn-1", func() {})
	if ok || attackerToken != 0 {
		t.Fatalf("the colliding Register must report (0, false), got token %d ok %v", attackerToken, ok)
	}

	// The attacker's finalizeTurn would Clear with the token it holds (0). It must erase nothing.
	c.Clear("turn-1", attackerToken)
	if !c.Cancel("turn-1") || !victim.Load() {
		t.Fatal("a colliding Clear must not blank the live owner's entry")
	}

	// The victim's own Clear, with its real token, removes the entry.
	c.Clear("turn-1", victimToken)
	if c.Cancel("turn-1") {
		t.Fatal("the owner's Clear must remove its own entry")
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
		go func() { defer wg.Done(); c.Clear(id, 1) }()
	}
	wg.Wait()
	// A final deterministic round proves the registry still functions after the storm.
	var called atomic.Bool
	c.Register("final", func() { called.Store(true) })
	if !c.Cancel("final") || !called.Load() {
		t.Fatal("the registry must still register and cancel after concurrent access")
	}
}
