package policy

import (
	"strings"
	"testing"
)

// KOP-203: the path_protection rule read a fixed list of argument NAMES
// ({"path","root","file","filepath","filename","directory","dir"}) while write_file and edit_file
// resolved their destination from a DIFFERENT list that also held file_path and target_path. The
// two disagreed, so edit_file {"target_path": ".env"} reached the filesystem with no inspection.
//
// WHY these cases: each one is an argument name through which a protected file was reachable. The
// destination_path case is the one no key list could ever have covered, and it is the reason the
// rule now answers from the value's SHAPE instead of its name.
func TestPathProtection_ProtectedFileDeniedUnderAnyArgumentName(t *testing.T) {
	rule := &pathProtectionRule{}
	names := []string{
		"path",             // covered before the fix
		"file_path",        // write_file resolves it; the rule did not read it
		"file",             // covered before the fix
		"target_path",      // edit_file resolves it; the rule did not read it
		"destination_path", // no list has ever held this; only a shape test catches it
		"anything_at_all",  // an MCP tool may name its path argument freely
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			args := `{"` + name + `":".env","content":"x"}`
			got := rule.Evaluate(&ToolCallRequest{ToolName: "write_file", Arguments: args}, nil)
			if got.Allowed {
				t.Fatalf("%s=.env was allowed: %+v", name, got)
			}
			if got.Rule != "path_protection" {
				t.Fatalf("denied by %q, want path_protection", got.Rule)
			}
		})
	}
}

// A protected path must be found wherever it sits in the argument document, because a tool may
// take a list of edits or a nested target object rather than a single string.
func TestPathProtection_FindsProtectedPathWhenNested(t *testing.T) {
	rule := &pathProtectionRule{}
	cases := map[string]string{
		"array":  `{"edits":[{"target_path":"docs/readme.md"},{"target_path":"wallet.json"}]}`,
		"nested": `{"target":{"location":{"file":"/etc/passwd"}}}`,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if got := rule.Evaluate(&ToolCallRequest{ToolName: "write_file", Arguments: args}, nil); got.Allowed {
				t.Fatalf("nested protected path allowed: %+v", got)
			}
		})
	}
}

// Traversal must be caught under an alias too. Before the fix it was checked only on the values
// the key list found.
func TestPathProtection_TraversalDeniedUnderAlias(t *testing.T) {
	rule := &pathProtectionRule{}
	args := `{"target_path":"../../etc/hosts"}`
	got := rule.Evaluate(&ToolCallRequest{ToolName: "edit_file", Arguments: args}, nil)
	if got.Allowed {
		t.Fatalf("traversal under target_path allowed: %+v", got)
	}
}

// The cost of scanning every value is that file CONTENT could be scanned too, and content
// mentions .env, roboticus.toml and /etc/ constantly. A shape test keeps content out: real content is
// long, or holds a line break, or both. Without this property the rule would deny routine writes,
// which is worse than the defect it fixes.
func TestPathProtection_ContentIsNotScanned(t *testing.T) {
	rule := &pathProtectionRule{}
	cases := map[string]string{
		"multi-line content names a protected path": `{"path":"docs/setup.md","content":"Step 1.\nCopy .env.example to .env\n"}`,
		"long single-line content":                  `{"path":"docs/setup.md","content":"` + strings.Repeat("a", 1100) + ` roboticus.toml"}`,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if got := rule.Evaluate(&ToolCallRequest{ToolName: "write_file", Arguments: args}, nil); !got.Allowed {
				t.Fatalf("ordinary write denied: %+v", got)
			}
		})
	}
}

// A shell payload is the one value exempt from the shape test. A heredoc or a long pipeline fails
// the length and line-break bounds, so the shape test alone would let "cat <<EOF > /etc/x" past.
func TestPathProtection_ShellPayloadScannedWhateverItsShape(t *testing.T) {
	rule := &pathProtectionRule{}
	args := `{"command":"cat <<EOF >> /etc/hosts\n127.0.0.1 evil\nEOF\n"}`
	if got := rule.Evaluate(&ToolCallRequest{ToolName: "bash", Arguments: args}, nil); got.Allowed {
		t.Fatalf("heredoc writing /etc/hosts allowed: %+v", got)
	}
}

// The other half of the shell-payload rule: the payload is scanned for protected patterns but is
// NOT given to the workspace_only absolute-path check. A command names absolute binaries as a
// matter of course, and denying those would be a new defect, not a fix.
func TestPathProtection_WorkspaceOnlyAllowsAbsoluteBinaryInCommand(t *testing.T) {
	rule := &pathProtectionRule{workspaceOnly: true, allowedPaths: []string{"/workspace"}}
	args := `{"command":"/usr/bin/ls -la"}`
	if got := rule.Evaluate(&ToolCallRequest{ToolName: "bash", Arguments: args}, nil); !got.Allowed {
		t.Fatalf("absolute binary in a command denied under workspace_only: %+v", got)
	}
}

// The denial reason must be the same on every run. Argument values arrive from a Go map, whose
// iteration order is random, so a candidate-first loop named a different pattern each time two
// protected paths appeared in one call, and the recorded reason could not be compared across
// turns (Rule 13: recorded state must be legible).
func TestPathProtection_DenialReasonIsDeterministic(t *testing.T) {
	rule := &pathProtectionRule{}
	args := `{"path":"wallet.json","target_path":".env","file":"roboticus.toml"}`
	first := rule.Evaluate(&ToolCallRequest{ToolName: "write_file", Arguments: args}, nil)
	for i := 0; i < 50; i++ {
		got := rule.Evaluate(&ToolCallRequest{ToolName: "write_file", Arguments: args}, nil)
		if got.Reason != first.Reason {
			t.Fatalf("reason changed between runs: %q then %q", first.Reason, got.Reason)
		}
	}
}
