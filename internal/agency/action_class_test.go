package agency

import "testing"

// The agency executes only observe/summarize/diagnose action classes (the
// configured AllowedActionClasses). All three are read-only intents and must be
// confined to read-only tools at execution — recorded 2026-06-09: a 'summarize'
// approval on a stale task spawned three self-funding workflows via
// orchestrate-subagents/retry-task because the action class gated the decision
// but not the execution tool surface.
func TestIsReadOnlyActionClass(t *testing.T) {
	readOnly := []string{"observe", "summarize", "diagnose", "  Summarize  ", "DIAGNOSE"}
	for _, c := range readOnly {
		if !IsReadOnlyActionClass(c) {
			t.Errorf("IsReadOnlyActionClass(%q) = false, want true", c)
		}
	}
	mutating := []string{"queue_scheduler_job", "remediate", "execute", "", "unknown"}
	for _, c := range mutating {
		if IsReadOnlyActionClass(c) {
			t.Errorf("IsReadOnlyActionClass(%q) = true, want false", c)
		}
	}
}
