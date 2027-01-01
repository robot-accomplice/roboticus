package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// envRecordingRunner keeps the env the script would have been started with.
type envRecordingRunner struct{ env []string }

func (r *envRecordingRunner) Run(_ context.Context, _ string, _ []string, _ string, env []string) ([]byte, []byte, error) {
	r.env = append([]string(nil), env...)
	return nil, nil, nil
}

func childEnvScript(t *testing.T) (dir, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell interpreter")
	}
	dir = t.TempDir()
	script = filepath.Join(dir, "s.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nenv\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, script
}

// A plugin script is third-party code. With sandbox.enabled = false it used to get the daemon's
// whole environment, ROBOTICUS_MASTER_KEY included (KOP-313). The listed passthrough still arrives.
func TestScriptEnvironmentDropsSecretsWithoutSandboxEnv(t *testing.T) {
	dir, script := childEnvScript(t)
	t.Setenv("ROBOTICUS_MASTER_KEY", "k")
	t.Setenv("GITHUB_TOKEN", "ghp_x")
	runner := &envRecordingRunner{}
	_, err := ExecuteScript(context.Background(), script, nil, time.Second, ScriptExecConfig{
		RootDir: dir, AllowAbsolutePath: true, AllowedInterpreters: []string{"sh"},
		EnvPassthrough: []string{"GITHUB_TOKEN"},
		BaseEnv:        map[string]string{"PLUGIN_SETTING": "v"},
		Runner:         runner,
	})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(runner.env, func(kv string) bool { return strings.HasPrefix(kv, "ROBOTICUS_MASTER_KEY=") }) {
		t.Fatalf("ROBOTICUS_MASTER_KEY reached the script: %v", runner.env)
	}
	for _, want := range []string{"GITHUB_TOKEN=ghp_x", "PLUGIN_SETTING=v"} {
		if !slices.Contains(runner.env, want) {
			t.Errorf("%s missing from the script env: %v", want, runner.env)
		}
	}
}

// The keystore and the database paths reach the script confiner, which denies reads of them.
func TestConfinedScriptGetsProtectedPaths(t *testing.T) {
	dir, script := childEnvScript(t)
	orig := confineScriptCommand
	t.Cleanup(func() { confineScriptCommand = orig })
	var got []string
	confineScriptCommand = func(name string, args, env, _, protected []string) (string, []string, []string, error) {
		got = protected
		return name, args, env, nil
	}
	protected := []string{"/inst/keystore.enc", "/inst/state.db"}
	_, err := ExecuteScript(context.Background(), script, nil, time.Second, ScriptExecConfig{
		RootDir: dir, AllowAbsolutePath: true, AllowedInterpreters: []string{"sh"},
		Confine: true, ProtectedPaths: protected, Runner: &envRecordingRunner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, protected) {
		t.Fatalf("confiner got protected %v, want %v", got, protected)
	}
}
