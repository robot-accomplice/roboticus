package pipeline

import (
	"path/filepath"
	"testing"

	"roboticus/internal/pipeline/pathroots"
)

// A per-turn workspace exists so that one turn's files cannot reach the next turn. The
// benchmark depends on it: in the 2026-12-03 Kimi run a report that row 10 wrote was read and
// repeated by row 12, which then failed on content it never produced. The override may only
// narrow the configured workspace. If it could widen it, any caller could move the tool sandbox.
func TestTurnWorkspace_OverrideNarrowsAndNeverWidens(t *testing.T) {
	root := t.TempDir()
	row := filepath.Join(root, "row-001")

	cases := []struct {
		name     string
		override string
		want     string
		wantErr  bool
	}{
		{"empty keeps the configured root", "", root, false},
		{"a directory inside the root is used", row, row, false},
		{"the root itself is allowed", root, root, false},
		{"a sibling of the root is refused", filepath.Join(filepath.Dir(root), "other"), "", true},
		{"a dot-dot escape is refused", filepath.Join(root, "..", "escape"), "", true},
		{"a relative path is refused", "row-001", "", true},
		{"a prefix that is not a parent is refused", root + "-evil", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveTurnWorkspace(root, tc.override)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("resolveTurnWorkspace(%q) = %q, want an error: an override outside the root widens the sandbox", tc.override, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveTurnWorkspace(%q): %v", tc.override, err)
			}
			if got != tc.want {
				t.Fatalf("resolveTurnWorkspace(%q) = %q, want %q", tc.override, got, tc.want)
			}
		})
	}
}

// With no configured root there is nothing the override could be inside, so it is refused
// rather than becoming the sandbox.
func TestTurnWorkspace_OverrideRefusedWithoutConfiguredRoot(t *testing.T) {
	if got, err := resolveTurnWorkspace("", t.TempDir()); err == nil {
		t.Fatalf("resolveTurnWorkspace with no root = %q, want an error", got)
	}
}

// The session is what the tools, the direct stages and the prompt read, so the turn's
// workspace must land there and not only on the input.
func TestTurnWorkspace_SessionCarriesTheTurnWorkspace(t *testing.T) {
	root := t.TempDir()
	row := filepath.Join(root, "row-002")
	p := &Pipeline{roots: pathroots.Roots{Workspace: root}}

	sess := NewSession("s", "agent", "Test")
	p.applyRuntimeSessionContext(sess, Input{Platform: "benchmark", Workspace: row})
	if sess.Workspace != row {
		t.Fatalf("session workspace = %q, want the turn workspace %q", sess.Workspace, row)
	}

	plain := NewSession("s2", "agent", "Test")
	p.applyRuntimeSessionContext(plain, Input{Platform: "api"})
	if plain.Workspace != root {
		t.Fatalf("session workspace without an override = %q, want the configured root %q", plain.Workspace, root)
	}
}
