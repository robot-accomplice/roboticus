package policy

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"roboticus/internal/agent/tools"
)

// The policy and the tool sandbox must agree about the workspace.
//
// THE DEFECT THIS PINS (bench, vince, 2026-11-17/18): pathProtectionRule in workspace_only
// mode allowed only /tmp and allowed_paths. It did not know the workspace. A bench run gives
// the model an isolated workspace and tells it that path, so the model wrote absolute paths
// inside it. The policy denied every one ("absolute path ... not in allowed paths
// (workspace_only mode)": 61 write_file, 5 read_file, 5 list_directory, 3 search_files,
// 3 bash, 1 edit_file in the vince ledger). tools.ResolvePath would have allowed each of them.
// The bench then scored the framework's refusal as the model's failure.
func TestPathProtection_AllowsAbsolutePathInsideWorkspace(t *testing.T) {
	ws := t.TempDir()
	cases := []struct{ tool, key, path string }{
		// Shapes copied from the recorded vince tool_calls inputs; only the root differs.
		{"write_file", "path", filepath.Join(ws, "my_functions.go")},
		{"search_files", "path", ws},
		{"list_directory", "path", ws},
		{"read_file", "path", filepath.Join(ws, "notes", "plan.md")},
	}
	engine := NewEngine(Config{WorkspaceOnly: true, Workspace: ws, MaxParamBytes: 102400, RateLimitPerMinute: 1000})
	for _, c := range cases {
		args, _ := json.Marshal(map[string]string{c.key: c.path})
		// Precondition: the sandbox allows this path. If it did not, the policy would be right to deny.
		if _, err := tools.ResolvePath(c.path, ws, &tools.ToolSandboxSnapshot{}); err != nil {
			t.Fatalf("%s: sandbox denies %q, so the test premise is wrong: %v", c.tool, c.path, err)
		}
		rule := &pathProtectionRule{}
		for _, r := range engine.rules {
			if pr, ok := r.(*pathProtectionRule); ok {
				rule = pr
			}
		}
		got := rule.Evaluate(&ToolCallRequest{ToolName: c.tool, Arguments: string(args)}, nil)
		if !got.Allowed {
			t.Errorf("%s %q: policy denied a path the sandbox allows: %+v", c.tool, c.path, got)
		}
	}
}

// The workspace grant must not widen confinement: a sibling of the workspace, and a path
// that only shares its prefix, stay denied.
func TestPathProtection_WorkspaceGrantDoesNotLeak(t *testing.T) {
	// Not t.TempDir(): on Linux it is under /tmp, which workspace_only mode always allows, so
	// a sibling there is allowed by the /tmp rule and the test proves nothing about the grant.
	// The rule only compares strings, so the root need not exist.
	parent := "/roboticus-policy-test"
	ws := parent + "/ws"
	engine := NewEngine(Config{WorkspaceOnly: true, Workspace: ws})
	var rule *pathProtectionRule
	for _, r := range engine.rules {
		if pr, ok := r.(*pathProtectionRule); ok {
			rule = pr
		}
	}
	for _, p := range []string{parent + "/other/x.go", ws + "-evil/x.go", "/Users/someone/secret.txt"} {
		args, _ := json.Marshal(map[string]string{"path": p})
		if got := rule.Evaluate(&ToolCallRequest{ToolName: "write_file", Arguments: string(args)}, nil); got.Allowed {
			t.Errorf("%q outside the workspace was allowed", p)
		}
	}
}
