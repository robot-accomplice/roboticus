package agency

import (
	"strings"
	"testing"
)

// TestMemoryCandidate_DiagnoseHydratesFullContentNoLookup pins the P1 fix: the
// autonomy loop's "inspect unresolved question" diagnose task must carry the FULL
// question content and tell the model the record is provided, so the model does
// not try to fetch the DB-resident entry with filesystem tools (recorded prod
// behavior: the model emits recall_memory inline, it leaks, never executes, and
// the agent reports "I can't reach it" — driving the capability-denial /
// task_deferral / internal_protocol guard storm). The runtime already has the
// content here, so hydrate it instead of an 80-char preview that invites a lookup.
func TestMemoryCandidate_DiagnoseHydratesFullContentNoLookup(t *testing.T) {
	// > 80 chars so the old memoryPreview would have truncated it.
	fullQ := "Which specific failover route configuration value still needs verification before we can confirm the path is correct end to end"
	c := memoryCandidate("mem-q", "sess-1", "unresolved_question", fullQ, "task-1", 8, "2026-06-23 12:00:00")

	if !strings.Contains(c.Summary, fullQ) {
		t.Fatalf("diagnose dispatch must hydrate the FULL question content, not a truncated preview; got: %q", c.Summary)
	}
	low := strings.ToLower(c.Summary)
	if !strings.Contains(low, "no lookup") && !strings.Contains(low, "do not fetch") &&
		!strings.Contains(low, "already provided") && !strings.Contains(low, "no retrieval") {
		t.Fatalf("dispatch must cue that the content is provided (no fetch needed); got: %q", c.Summary)
	}
}
