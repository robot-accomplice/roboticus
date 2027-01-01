package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type recordingRunner struct{ calls int }

func (r *recordingRunner) Run(context.Context, string, []string, string, []string) ([]byte, []byte, error) {
	r.calls++
	return nil, nil, nil
}

// A confined script must FAIL CLOSED: when the OS confiner is unavailable (no sandbox-exec,
// no Landlock, an unsupported OS), the script does not run at all. Running it unconfined
// instead would silently reopen KOP-423 on exactly the hosts where confinement broke.
func TestConfinedScriptRefusesWhenConfinementUnavailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell interpreter")
	}
	orig := confineScriptCommand
	t.Cleanup(func() { confineScriptCommand = orig })
	confineScriptCommand = func(string, []string, []string, []string, []string) (string, []string, []string, error) {
		return "", nil, nil, errors.New("confiner missing")
	}

	dir := t.TempDir()
	script := filepath.Join(dir, "s.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho hi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	_, err := ExecuteScript(context.Background(), script, nil, time.Second, ScriptExecConfig{
		RootDir:             dir,
		AllowAbsolutePath:   true,
		AllowedInterpreters: []string{"sh"},
		Confine:             true,
		Runner:              runner,
	})
	if err == nil || !strings.Contains(err.Error(), "sandbox.confine_scripts") {
		t.Fatalf("want a refusal that names the opt-out key, got %v", err)
	}
	if runner.calls != 0 {
		t.Fatalf("script ran %d time(s) without confinement", runner.calls)
	}
}

// sandbox.confine_scripts is ON unless the operator turns it off. Hosts run with
// sandbox.enabled = false, so if script confinement followed that key no host would get it.
// A config written before the key existed must therefore load as confined.
func TestConfineScriptsDefaultsOn(t *testing.T) {
	if !DefaultConfig().Sandbox.ConfineScripts {
		t.Fatal("DefaultConfig must confine plugin scripts")
	}
	load := func(body string) Config {
		t.Helper()
		path := filepath.Join(t.TempDir(), "roboticus.toml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfigFromFile(path)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		return cfg
	}
	if !load("[sandbox]\nenabled = false\n").Sandbox.ConfineScripts {
		t.Error("a config that predates confine_scripts must still confine scripts")
	}
	if load("[sandbox]\nconfine_scripts = false\n").Sandbox.ConfineScripts {
		t.Error("an explicit confine_scripts = false must be honoured")
	}
}

// The writable roots a script gets are the operator's script workspace and allowed paths,
// never the instance dir: that holds state.db, roboticus.toml and the keystore.
func TestScriptWritableRootsAreOperatorChosen(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Skills.WorkspaceDir = "/scratch/scripts"
	cfg.Sandbox.AllowedPaths = []string{"/data/shared"}
	got := cfg.ScriptWritableRoots()
	want := []string{"/scratch/scripts", "/data/shared"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ScriptWritableRoots() = %v, want %v", got, want)
	}
}
