package api

import "sync"

// exerciseRunRegistry tracks which models currently have a dashboard-initiated
// exercise running, so the Comparison surface can show a spinner and reject a
// duplicate concurrent run for the same model. Process-global (one daemon).
type exerciseRunRegistry struct {
	mu      sync.Mutex
	running map[string]bool
}

var exerciseRuns = &exerciseRunRegistry{running: map[string]bool{}}

// start marks a model as running. It returns false if one is already in flight, so
// the caller can reject the duplicate without spawning a second run.
func (r *exerciseRunRegistry) start(model string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running[model] {
		return false
	}
	r.running[model] = true
	return true
}

func (r *exerciseRunRegistry) finish(model string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.running, model)
}

func (r *exerciseRunRegistry) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.running))
	for m := range r.running {
		out = append(out, m)
	}
	return out
}
