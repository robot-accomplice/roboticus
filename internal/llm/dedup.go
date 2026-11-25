package llm

import (
	"context"
	"sync"
)

// Dedup collapses concurrent identical requests: while one call is in flight, an identical
// request waits for that call's result instead of hitting the provider again. A FINISHED call is
// never replayed. A later identical request is a new question (a recovery pass re-asks the model
// on purpose), so it must reach the provider.
type Dedup struct {
	mu       sync.Mutex
	inflight map[string]*inflightEntry
}

type inflightEntry struct {
	done     chan struct{}
	response *Response
	err      error
}

// NewDedup creates a dedup tracker.
func NewDedup() *Dedup {
	return &Dedup{inflight: make(map[string]*inflightEntry)}
}

// Do executes fn only if no identical request is already in-flight.
// Concurrent callers with the same key share the result; shared reports that this caller joined
// another caller's call instead of running fn, so the caller can record that no inference ran
// for it.
func (d *Dedup) Do(ctx context.Context, key string, fn func() (*Response, error)) (resp *Response, shared bool, err error) {
	d.mu.Lock()
	if entry, ok := d.inflight[key]; ok {
		d.mu.Unlock()
		select {
		case <-entry.done:
			return entry.response, true, entry.err
		case <-ctx.Done():
			return nil, true, ctx.Err()
		}
	}

	entry := &inflightEntry{done: make(chan struct{})}
	d.inflight[key] = entry
	d.mu.Unlock()

	entry.response, entry.err = fn()

	d.mu.Lock()
	delete(d.inflight, key)
	d.mu.Unlock()
	close(entry.done)

	return entry.response, false, entry.err
}
