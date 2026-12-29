package inflight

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
// A turn id is caller-suppliable (pipeline.Input.TurnID flows straight from the API request body), so
// the map slot cannot be keyed by id alone with last-writer-wins: a caller who submits a colliding id
// would otherwise overwrite an in-flight turn's cancel or blank it via Clear, hijacking or defeating
// another session's interrupt. Ownership is therefore token-scoped. Register mints a token, refuses to
// replace a slot a live turn already owns, and hands the token back; Clear removes only the entry
// whose token matches. A turn holds only its own token, so it can clear only what it registered and a
// colliding id changes nothing about the live owner's entry.
//
// Locking is modelled on TaskTracker: one mutex guards the map. The one rule the map alone does not
// enforce is that a CancelFunc must not run under the registry mutex -- a CancelFunc that re-enters
// the registry (a run clearing its own entry as it unwinds) would deadlock. So Cancel reads the func
// under the lock and invokes it after releasing.
type TurnCanceller struct {
	mu        sync.Mutex
	cancels   map[string]cancelEntry
	nextToken uint64
}

// cancelEntry is one live registration: the turn's CancelFunc and the ownership token that scopes a
// later Clear to the registration that created it.
type cancelEntry struct {
	cancel context.CancelFunc
	token  uint64
}

// NewTurnCanceller creates an empty registry.
func NewTurnCanceller() *TurnCanceller {
	return &TurnCanceller{cancels: make(map[string]cancelEntry)}
}

// Register records the CancelFunc for a turn id and returns an ownership token plus whether it took
// the slot. It refuses to replace an entry a live turn already holds: because the turn id is
// caller-suppliable, overwriting would let a colliding id hijack another turn's cancel, so the
// existing owner keeps the cancellable context and Register reports (0, false). A turn id is minted
// once per turn and cleared at turn end, so a legitimate later reuse (a resumed turn) finds the slot
// empty and registers normally. The returned token must be passed to Clear so a turn clears only its
// own entry.
func (c *TurnCanceller) Register(turnID string, cancel context.CancelFunc) (uint64, bool) {
	if turnID == "" || cancel == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, occupied := c.cancels[turnID]; occupied {
		return 0, false
	}
	c.nextToken++
	token := c.nextToken
	c.cancels[turnID] = cancelEntry{cancel: cancel, token: token}
	return token, true
}

// Cancel invokes the CancelFunc registered for a turn id and reports whether one was found. The func
// is invoked OUTSIDE the mutex: holding the lock across a CancelFunc that re-enters the registry
// would deadlock. An unregistered id reports false without panicking, so a barge-in that races a
// turn's own finalize-and-clear is a no-op rather than a crash.
func (c *TurnCanceller) Cancel(turnID string) bool {
	c.mu.Lock()
	entry, ok := c.cancels[turnID]
	c.mu.Unlock()
	if !ok {
		return false
	}
	entry.cancel()
	return true
}

// Clear removes a turn's entry, but only when the token matches the one Register returned to the
// owner, so a turn can clear only the entry it registered. finalizeTurn calls it at turn end so a
// Cancel arriving afterward finds nothing and does not double-invoke a CancelFunc whose context has
// already been cancelled. A caller that never took the slot holds token 0 (Register reported false)
// and clears nothing, so a colliding turn id cannot blank the live owner's entry.
func (c *TurnCanceller) Clear(turnID string, token uint64) {
	if token == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.cancels[turnID]; ok && entry.token == token {
		delete(c.cancels, turnID)
	}
}
