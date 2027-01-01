//go:build darwin

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The 2026-09-30 incident, replayed for real: the instance home holds the config and the agent
// workspace, and a command run from the workspace deletes `../*`. With the real OS runner and the
// real confiner, the home must survive and the denial must reach the model.
func TestBashTool_DarwinCannotDeleteInstanceHome(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "workspace")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, "roboticus.toml")
	if err := os.WriteFile(config, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := (&BashTool{}).Execute(context.Background(),
		`{"command":"rm -rf ../*; echo keep > kept.txt"}`, &Context{Workspace: ws})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatalf("rm -rf ../* from the workspace deleted the instance config: %v\n%s", err, res.Output)
	}
	if _, err := os.Stat(filepath.Join(ws, "kept.txt")); err != nil {
		t.Errorf("a write inside the workspace must still work: %v", err)
	}
	if !strings.Contains(res.Output, "Operation not permitted") {
		t.Errorf("the model must see why the delete failed, got:\n%s", res.Output)
	}
}

// Tools that honour TMPDIR get scratch space inside the workspace. (Bare macOS `mktemp` ignores
// TMPDIR and uses the per-user /var/folders dir, which stays denied: it is host temp space.)
func TestBashTool_DarwinTmpdirScratchWorks(t *testing.T) {
	ws := t.TempDir()
	res, err := (&BashTool{}).Execute(context.Background(), `{"command":"mktemp \"$TMPDIR/probe.XXXXXX\""}`, &Context{Workspace: ws})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := strings.TrimSpace(res.Output)
	resolved, _ := filepath.EvalSymlinks(ws)
	if !strings.HasPrefix(got, ws) && !strings.HasPrefix(got, resolved) {
		t.Fatalf("mktemp made %q, want a file under the workspace's private TMPDIR", got)
	}
}
