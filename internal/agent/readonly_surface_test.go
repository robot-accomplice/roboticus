package agent

import "testing"

// Under a read-only agency action (observe/summarize/diagnose) the loop must
// block any tool that makes execution progress. Recorded 2026-06-09: a
// 'summarize' approval called orchestrate-subagents and retry-task — both
// MakesExecutionProgress — spawning three self-funding workflows. task-status
// (read-only) is exactly what a summarize should use and must stay allowed.
func TestMutatingToolBlockedUnderReadOnlySurface(t *testing.T) {
	readOnly := NewSession("s-ro", "agency", "Agency")
	readOnly.SetReadOnlyToolSurface(true)
	fullSurface := NewSession("s-full", "agency", "Agency") // default: not confined

	cases := []struct {
		name string
		sess *Session
		tool string
		want bool
	}{
		{"delegation blocked under read-only", readOnly, "orchestrate-subagents", true},
		{"scheduling blocked under read-only", readOnly, "retry-task", true},
		{"read tool allowed under read-only", readOnly, "task-status", false},
		{"recall allowed under read-only", readOnly, "recall_memory", false},
		{"mutating allowed under full surface", fullSurface, "orchestrate-subagents", false},
		{"nil session never blocks", nil, "orchestrate-subagents", false},
	}
	for _, c := range cases {
		if got := mutatingToolBlockedUnderReadOnlySurface(c.sess, c.tool); got != c.want {
			t.Errorf("%s: mutatingToolBlockedUnderReadOnlySurface(%q) = %v, want %v", c.name, c.tool, got, c.want)
		}
	}
}
