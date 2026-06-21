package api

import "sync"

// exerciseProgress is the live state of a dashboard-initiated model exercise, so the
// Comparison surface can show a per-model progress bar (done/total) and a failed run
// reports its reason instead of the spinner silently clearing (no-silent-failures).
type exerciseProgress struct {
	Done   int    // prompts completed
	Total  int    // total prompts in the matrix (0 until the header arrives)
	Status string // "running" | "failed"
	Err    string // failure reason when Status=="failed"
}

// exerciseRunRegistry tracks dashboard-initiated exercises per model. Process-global
// (one daemon). A "running" entry drives the live progress bar; a "failed" entry
// persists (so the UI can show the reason) until the next start() for that model.
type exerciseRunRegistry struct {
	mu   sync.Mutex
	runs map[string]*exerciseProgress
}

var exerciseRuns = &exerciseRunRegistry{runs: map[string]*exerciseProgress{}}

// start marks a model as running (clearing any prior failed entry). It returns false
// if a run is already IN FLIGHT for the model, so the caller can reject the duplicate.
func (r *exerciseRunRegistry) start(model string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.runs[model]; ok && cur.Status == "running" {
		return false
	}
	r.runs[model] = &exerciseProgress{Status: "running"}
	return true
}

// progress records done/total for a running model, advancing the bar.
func (r *exerciseRunRegistry) progress(model string, done, total int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.runs[model]; ok && cur.Status == "running" {
		cur.Done = done
		if total > 0 {
			cur.Total = total
		}
	}
}

// fail marks a model's run failed, keeping the entry so the UI surfaces the reason.
func (r *exerciseRunRegistry) fail(model, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[model] = &exerciseProgress{Status: "failed", Err: reason}
}

// finish clears a model's (successful) run.
func (r *exerciseRunRegistry) finish(model string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, model)
}

// snapshot returns per-model run state for the comparison topic: each entry is
// {model, done, total, status, error}. The UI renders the progress bar and any
// failed-run reason from this.
func (r *exerciseRunRegistry) snapshot() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]map[string]any, 0, len(r.runs))
	for model, p := range r.runs {
		out = append(out, map[string]any{
			"model":  model,
			"done":   p.Done,
			"total":  p.Total,
			"status": p.Status,
			"error":  p.Err,
		})
	}
	return out
}
