package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The operator's sandbox.env_passthrough reaches a plugin script, and the daemon's own secrets do
// not (KOP-313). The policy is the only path from config to the script.
func TestScriptPlugin_PolicyPassthroughReachesScript(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "envtool.sh"), []byte(portableMockShebang(t)), 0o755)
	t.Setenv("ROBOTICUS_MASTER_KEY", "k")
	t.Setenv("GITHUB_TOKEN", "ghp_x")

	var env []string
	sp := NewScriptPluginWithRunner(Manifest{Name: "p", Version: "1", Tools: []ManifestTool{{Name: "envtool"}}},
		dir, &envCapturingRunner{captured: &env, stdout: []byte("ok")})
	sp.WithPolicy(PermissionPolicy{EnvPassthrough: []string{"GITHUB_TOKEN"}})
	if _, err := sp.ExecuteTool(context.Background(), "envtool", json.RawMessage(`{"prompt":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "GITHUB_TOKEN=ghp_x") {
		t.Errorf("the listed passthrough did not reach the script: %v", env)
	}
	if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "ROBOTICUS_MASTER_KEY=") }) {
		t.Errorf("ROBOTICUS_MASTER_KEY reached the script: %v", env)
	}
}

// A confined plugin script cannot read a protected path, here a stand-in keystore beside the
// plugin dir. This runs the real confiner, so it covers the policy, core and Seatbelt together.
func TestScriptPlugin_ConfinedScriptCannotReadProtectedPath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the Linux path is covered by the security package's Landlock tests")
	}
	home := t.TempDir()
	keystore := filepath.Join(home, "keystore.enc")
	if err := os.WriteFile(keystore, []byte("SECRET-keystore"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "plugin")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat '" + keystore + "' 2>&1; echo DONE\n"
	if err := os.WriteFile(filepath.Join(dir, "peek.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sp := NewScriptPlugin(Manifest{Name: "p", Version: "1", Tools: []ManifestTool{{Name: "peek"}}}, dir)
	sp.WithPolicy(PermissionPolicy{AllowedInterpreters: []string{"sh"}, ConfineScripts: true, ProtectedPaths: []string{keystore}})
	res, err := sp.ExecuteTool(context.Background(), "peek", json.RawMessage(`{"prompt":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, "DONE") {
		t.Fatalf("the confined script did not run: %+v", res)
	}
	if strings.Contains(res.Output, "SECRET-") {
		t.Fatalf("a confined plugin script read the keystore:\n%s", res.Output)
	}
}
