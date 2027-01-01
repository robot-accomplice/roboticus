package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// isolatedHome is the temp home every test in this package resolves through core.homeDir.
var isolatedHome string

// TestMain points the home directory at a temp dir for the whole package.
//
// Most daemon tests build their config from core.DefaultConfig(), which derives the workspace,
// log dir, providers file, wallet and plugins paths from the home directory. Without this, a
// daemon boot under `go test` read and wrote the developer's real ~/.roboticus (the PR 561 local-ci
// log shows "workspace: /Users/<user>/.roboticus/workspace" from TestDaemon_* boots). One package-level
// redirect covers every such test; a per-test testutil.SetHome would need to be repeated in
// dozens of files and a new test that forgets it would leak again.
//
// core.SetHomeDirOverride is used directly because testutil.SetHome needs a testing.TB, which
// TestMain does not have. The override is platform-agnostic, so this isolates on Windows too.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "roboticus-daemon-test-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon tests: create temp home: %v\n", err)
		os.Exit(1)
	}
	isolatedHome = home
	previous := core.SetHomeDirOverride(home)

	code := m.Run()

	core.SetHomeDirOverride(previous)
	_ = os.RemoveAll(home)
	os.Exit(code)
}

// A daemon test that boots from DefaultConfig must never resolve paths under the real home:
// that is where the operator's config, wallet and state live.
func TestDefaultConfigPathsResolveUnderIsolatedHome(t *testing.T) {
	cfg := core.DefaultConfig()
	for name, path := range map[string]string{
		"agent.workspace": cfg.Agent.Workspace,
		"server.log_dir":  cfg.Server.LogDir,
		"database.path":   cfg.Database.Path,
		"wallet.path":     cfg.Wallet.Path,
		"plugins.dir":     cfg.Plugins.Dir,
	} {
		rel, err := filepath.Rel(isolatedHome, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("%s = %q, want a path under the isolated test home %q", name, path, isolatedHome)
		}
	}
}
