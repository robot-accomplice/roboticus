package llm

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// providerSlotState holds the counting semaphore and live queue counters for a
// provider with MaxConcurrency > 0.
type providerSlotState struct {
	sem      chan struct{}
	inFlight atomic.Int64
	waiting  atomic.Int64
}

var (
	providerSlotsMu sync.Mutex
	providerSlots   = map[string]*providerSlotState{}
)

func getProviderSlotState(name string, maxConcurrency int) *providerSlotState {
	providerSlotsMu.Lock()
	defer providerSlotsMu.Unlock()
	st := providerSlots[name]
	if st == nil {
		st = &providerSlotState{sem: make(chan struct{}, maxConcurrency)}
		providerSlots[name] = st
	}
	return st
}

// QueueWaitTracker records provider-slot queue wait time and live queue state
// for a single turn so per-turn deadlines charge service time rather than queue
// wait and liveness watchers can report real queue position.
type QueueWaitTracker struct {
	totalWaitNs atomic.Int64

	mu       sync.RWMutex
	queued   bool
	ahead    int
	provider string
}

type queueWaitTrackerKey struct{}

// WithQueueWaitTracker attaches a QueueWaitTracker to ctx if one is not already
// present, returning the derived context and active tracker.
func WithQueueWaitTracker(ctx context.Context) (context.Context, *QueueWaitTracker) {
	if existing := QueueWaitFromContext(ctx); existing != nil {
		return ctx, existing
	}
	t := &QueueWaitTracker{}
	return context.WithValue(ctx, queueWaitTrackerKey{}, t), t
}

// QueueWaitFromContext returns the active QueueWaitTracker on ctx, or nil.
func QueueWaitFromContext(ctx context.Context) *QueueWaitTracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(queueWaitTrackerKey{}).(*QueueWaitTracker)
	return t
}

// EnterQueue marks the turn as waiting behind ahead callers on provider.
func (t *QueueWaitTracker) EnterQueue(provider string, ahead int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.queued = true
	t.ahead = ahead
	t.provider = provider
	t.mu.Unlock()
}

// LeaveQueue clears the active queued state and adds waited to the turn's
// accumulated queue-wait duration.
func (t *QueueWaitTracker) LeaveQueue(waited time.Duration) {
	if t == nil {
		return
	}
	if waited > 0 {
		t.totalWaitNs.Add(int64(waited))
	}
	t.mu.Lock()
	t.queued = false
	t.ahead = 0
	t.provider = ""
	t.mu.Unlock()
}

// RecordWait adds a completed queue wait directly (used by tests and callers
// that measure queue wait outside acquireProviderSlot).
func (t *QueueWaitTracker) RecordWait(waited time.Duration) {
	if t == nil || waited <= 0 {
		return
	}
	t.totalWaitNs.Add(int64(waited))
}

// TotalWait returns the cumulative duration this turn spent waiting for a
// provider slot.
func (t *QueueWaitTracker) TotalWait() time.Duration {
	if t == nil {
		return 0
	}
	return time.Duration(t.totalWaitNs.Load())
}

// Snapshot returns whether the turn is currently waiting in a provider queue,
// how many callers are ahead of it, and the provider name.
func (t *QueueWaitTracker) Snapshot() (queued bool, ahead int, provider string) {
	if t == nil {
		return false, 0, ""
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.queued, t.ahead, t.provider
}
