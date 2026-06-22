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

// The dispatch backstop must fail CLOSED: a tool that is not provably read-only
// (an unclassified MCP write tool reachable via request_tools) must be blocked
// under a read-only agency action, not allowed through because the semantics map
// doesn't recognize it as a writer. Recorded fail-open: an OperationUnknown MCP
// tool slipped the MakesExecutionProgress predicate.
func TestMutatingToolBlockedUnderReadOnlySurface_BlocksUnknownTools(t *testing.T) {
	readOnly := NewSession("s-ro", "agency", "Agency")
	readOnly.SetReadOnlyToolSurface(true)

	cases := []struct {
		name string
		tool string
		want bool
	}{
		{"unknown MCP write blocked", "mcp__slack__send_message", true},
		{"unknown write blocked", "create_file", true},
		{"unknown MCP github write blocked", "mcp__github__create_pull_request", true},
		{"known read-only allowed", "recall_memory", false},
		{"known inspection allowed", "task-status", false},
	}
	for _, c := range cases {
		if got := mutatingToolBlockedUnderReadOnlySurface(readOnly, c.tool); got != c.want {
			t.Errorf("%s: mutatingToolBlockedUnderReadOnlySurface(%q) = %v, want %v", c.name, c.tool, got, c.want)
		}
	}
}
