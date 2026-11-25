package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

// THE RULE IS WRITTEN ONCE.
//
// Dispatch asked "is this tool blocked by the read-only surface" through the helper above, but
// request_tools wrote the same test out by hand twice more: once for a requested tool and once
// for each companion that tool pulls in. Three copies of one rule can disagree after a change to
// any one of them, and the copy that stops being updated is the hole. This test fails when a new
// copy appears.
//
// It reads the package source, so it also proves the pattern can match: readonly_surface.go must
// be found, or an empty result would pass the test while proving nothing.
func TestReadOnlySurfaceRuleHasOneReadPoint(t *testing.T) {
	const marker = "ReadOnlyToolSurface()"
	const owner = "readonly_surface.go"

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	foundOwner := false
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !strings.Contains(string(src), marker) {
			continue
		}
		if name == owner {
			foundOwner = true
			continue
		}
		t.Errorf("%s tests the read-only tool surface itself. Call "+
			"mutatingToolBlockedUnderReadOnlySurface instead, so the rule stays in one place.", name)
	}
	if !foundOwner {
		t.Fatalf("%s does not contain %q, so this test cannot detect a second copy", owner, marker)
	}
}
