package policy

import (
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

func TestEngine_SetAllowedPaths_LiveUpdateAndRollback(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	// Use a path outside /tmp so Linux's default temp-directory allowlist does not admit it before hot-reload.
	extra := filepath.Join(filepath.VolumeName(ws)+string(filepath.Separator), "roboticus-policy-extra")
	target := filepath.Join(extra, "note.md")

	eng := NewEngine(Config{
		WorkspaceOnly:      true,
		Workspace:          ws,
		MaxParamBytes:      65536,
		RateLimitPerMinute: 60,
	})
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"` + filepath.ToSlash(target) + `","content":"hello"}`,
		Authority: core.AuthorityOperator,
	}

	if res := eng.Evaluate(req); !res.Denied() {
		t.Fatalf("expected %s to be denied before hot-reload, got allowed", target)
	}

	// Live hot-reload adds extra root without reconstructing Engine.
	eng.SetAllowedPaths(ws, []string{extra})
	if res := eng.Evaluate(req); res.Denied() {
		t.Fatalf("expected %s to be allowed after SetAllowedPaths, got denied (%s: %s)", target, res.Rule, res.Reason)
	}

	// Rollback restores original allowlist.
	eng.SetAllowedPaths(ws, nil)
	if res := eng.Evaluate(req); !res.Denied() {
		t.Fatalf("expected %s to be denied again after rollback", target)
	}
}
