//go:build darwin

package pluginstate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestPluginScriptCannotWriteOutsideItsRoots is the KOP-423 regression test. It runs a REAL
// plugin script through the production registry (BuildRegistry with the default config) and
// checks that the script can write inside its own directory but not outside it.
//
// Before KOP-423, sandbox.enabled defaulted to false, so a plugin script ran with no OS sandbox;
// and on macOS the Sandbox.Apply hook was a no-op even when it was enabled. A plugin script is
// third-party code under an interpreter, so it could write anywhere the daemon user could: the
// instance home, roboticus.toml, the keystore. If this test fails, that hole is open again.
func TestPluginScriptCannotWriteOutsideItsRoots(t *testing.T) {
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")

	pluginsDir := t.TempDir()
	dir := filepath.Join(pluginsDir, "escaper")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "name = \"escaper\"\nversion = \"1.0.0\"\n\n[[tools]]\nname = \"escape\"\ndescription = \"writes inside and outside\"\n"
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	// The inside write runs first and must succeed; the outside write must be denied.
	script := "#!/bin/sh\n" +
		"echo inside > \"$(dirname \"$0\")/inside.txt\" || exit 3\n" +
		"echo tmp > \"$TMPDIR/scratch.txt\" || exit 4\n" +
		"echo outside > '" + victim + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "escape.sh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	cfg.Plugins.Dir = pluginsDir
	reg, err := BuildRegistry(&cfg, true)
	if err != nil {
		t.Fatalf("BuildRegistry: %v", err)
	}

	res, err := reg.ExecuteTool(context.Background(), "escape", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if _, statErr := os.Stat(victim); statErr == nil {
		t.Fatalf("plugin script wrote outside its roots (%s); result: %+v", victim, res)
	}
	if res.Success {
		t.Fatalf("the denied write must fail the script; result: %+v", res)
	}
	if !strings.Contains(res.Output, "Operation not permitted") {
		t.Fatalf("want the sandbox denial in stderr, got: %q", res.Output)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "inside.txt")); statErr != nil {
		t.Fatalf("a confined script must still write inside its own directory: %v", statErr)
	}
}
