// Code organization: part of package pipeline, split from turn_diagnostics.go (~500-line cap).
//
// The turn's provider rate-limit observation (KOP-191 (#439)): bound to the RECORDER rather than to a
// pipeline stage, because the diagnostics flush is the one path every turn takes -- including
// turns that die in inference before any post-inference stage runs, which are precisely the
// turns whose provider failure needs explaining.
package turndiag

import "roboticus/internal/llm"

// AttachRateLimitCollector binds the turn's provider rate-limit collector.
func (r *TurnDiagnosticsRecorder) AttachRateLimitCollector(c *llm.RateLimitCollector) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rateLimits = c
}

// NoteRateLimitJSON records the turn's provider rate-limit observation on the summary and
// marks the recorder dirty when it CHANGED.
//
// Marking dirty is the load-bearing half. SnapshotForFlush skips a flush entirely when
// nothing is dirty, and neither attaching a collector nor observing a provider response
// touches the recorder — so an observation that arrives after the last event-generating
// action was computed and then silently discarded. New information is exactly what dirty
// is supposed to mean (KOP-191 (#439)).
func (r *TurnDiagnosticsRecorder) NoteRateLimitJSON(encoded string) {
	if r == nil || encoded == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.summary.ProviderRateLimitJSON == encoded {
		return
	}
	r.summary.ProviderRateLimitJSON = encoded
	r.dirty = true
}

// RateLimitCollector returns the bound collector, or nil.
func (r *TurnDiagnosticsRecorder) RateLimitCollector() *llm.RateLimitCollector {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rateLimits
}
