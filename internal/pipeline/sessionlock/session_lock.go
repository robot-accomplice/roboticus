// Package sessionlock serializes the turns of one session. It never imports internal/pipeline.
package sessionlock

import "sync"

type entry struct {
	mu   sync.Mutex
	refs int
}

// Locks holds one mutex per key while a turn holds or waits for it. The zero value is ready to use.
type Locks struct {
	mu sync.Mutex
	m  map[string]*entry
}

// Acquire blocks until the lock for key is free, takes it, and returns the release function. The
// entry for key is removed when no turn holds or waits for it.
func (l *Locks) Acquire(key string) func() {
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[string]*entry)
	}
	e := l.m[key]
	if e == nil {
		e = &entry{}
		l.m[key] = e
	}
	e.refs++
	l.mu.Unlock()

	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		l.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
}
