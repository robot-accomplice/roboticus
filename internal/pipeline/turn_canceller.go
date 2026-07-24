package pipeline

import (
	"context"
	"sync"
)

// TurnCanceller maps a turn id to the CancelFunc of the context that turn runs under, so a turn can
// be cancelled from OUTSIDE the goroutine executing it. Run has always derived a cancelable context,
// but nothing held its cancel where another goroutine could reach it: an operator or a barge-in had
// no way to stop a turn already in flight. The registry is that reach.
//
// The turn owns its lifecycle: it Registers its cancel once the turn id exists (stage 6) and Clears
// it in finalizeTurn, so an entry is present exactly while the turn is live. A Cancel that races a
// turn which already finalized finds nothing and is a harmless no-op rather than a cancel of a reused
// context.
//
// Locking is modelled on TaskTracker: one mutex guards the map. The one rule the map alone does not
// enforce is that a CancelFunc must not run under the registry mutex -- a CancelFunc that re-enters
// the registry (a run clearing its own entry as it unwinds) would deadlock. So Cancel reads the func
// under the lock and invokes it after releasing.
type TurnCanceller struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

// NewTurnCanceller creates an empty registry.
func NewTurnCanceller() *TurnCanceller {
	return &TurnCanceller{cancels: make(map[string]context.CancelFunc)}
}

// Register records the CancelFunc for a turn id. A turn id is minted once per turn, so a later
// Register for the same id (a resumed turn reusing an id) deliberately replaces the prior entry:
// the live context is the one that must be cancellable.
func (c *TurnCanceller) Register(turnID string, cancel context.CancelFunc) {
	if turnID == "" || cancel == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancels[turnID] = cancel
}

// Cancel invokes the CancelFunc registered for a turn id and reports whether one was found. The func
// is invoked OUTSIDE the mutex: holding the lock across a CancelFunc that re-enters the registry
// would deadlock. An unregistered id reports false without panicking, so a barge-in that races a
// turn's own finalize-and-clear is a no-op rather than a crash.
func (c *TurnCanceller) Cancel(turnID string) bool {
	c.mu.Lock()
	cancel, ok := c.cancels[turnID]
	c.mu.Unlock()
	if !ok {
		return false
	}
	cancel()
	return true
}

// Clear removes a turn's entry. finalizeTurn calls it at turn end so a Cancel arriving afterward
// finds nothing and does not double-invoke a CancelFunc whose context has already been cancelled.
func (c *TurnCanceller) Clear(turnID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.cancels, turnID)
}
