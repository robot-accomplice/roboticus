package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// envRunner records the argv AND env that reach the runner. Confinement is an argv/env rewrite
// applied before the runner is called, so the runner's view is the thing to assert on.
type envRunner struct {
	calls int
	name  string
	args  []string
	env   []string
}

func (r *envRunner) Run(_ context.Context, name string, args []string, _ string, env []string) ([]byte, []byte, error) {
	r.calls++
	r.name, r.args, r.env = name, append([]string(nil), args...), append([]string(nil), env...)
	return []byte("ok"), nil, nil
}

type confineCall struct {
	name      string
	roots     []string
	protected []string
}

// stubConfiner replaces the platform confiner for one test and records what it was asked to do.
func stubConfiner(t *testing.T, fail error) *[]confineCall {
	t.Helper()
	var calls []confineCall
	prev := confineCommand
	confineCommand = func(name string, args, env, roots, protected []string) (string, []string, []string, error) {
		calls = append(calls, confineCall{name: name, roots: append([]string(nil), roots...), protected: append([]string(nil), protected...)})
		if fail != nil {
			return "", nil, nil, fail
		}
		return "confiner", append([]string{"--", name}, args...), append(env, "CONFINED=1"), nil
	}
	t.Cleanup(func() { confineCommand = prev })
	return &calls
}

// The 2026-09-30 soak lost its instance home to a model-written rm run through this tool. A
// confined command is the default: no flag is needed to be safe.
func TestBashTool_ConfinesByDefault(t *testing.T) {
	calls := stubConfiner(t, nil)
	ws := t.TempDir()
	allowed := t.TempDir()
	extra := t.TempDir()
	r := &envRunner{}
	tctx := &Context{Workspace: ws, AllowedPaths: []string{allowed}, BashExtraWritableRoots: []string{extra}, Runner: r}

	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"echo hi"}`, tctx); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("confiner called %d times, want 1", len(*calls))
	}
	if r.name != "confiner" || !slices.Contains(r.env, "CONFINED=1") {
		t.Fatalf("the runner received the unconfined command %q %v", r.name, r.args)
	}
	roots := (*calls)[0].roots
	for _, want := range []string{ws, allowed, extra} {
		if !slices.Contains(roots, want) {
			t.Errorf("writable roots %v are missing %s", roots, want)
		}
	}
	// The instance home is the workspace's parent. Granting it would re-open the exact hole.
	if slices.Contains(roots, filepath.Dir(ws)) {
		t.Errorf("writable roots %v include the workspace's parent", roots)
	}
}

// A private TMPDIR keeps mktemp and friends working without granting the shared /tmp, which a
// 2026-09-15 soak cron turn emptied with rm -rf /tmp/*.
func TestBashTool_ConfinedCommandGetsPrivateTmp(t *testing.T) {
	stubConfiner(t, nil)
	ws := t.TempDir()
	r := &envRunner{}
	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"true"}`, &Context{Workspace: ws, Runner: r}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var tmpdir string
	for _, kv := range r.env {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
			tmpdir = v
		}
	}
	if tmpdir == "" || !strings.HasPrefix(tmpdir, ws+string(filepath.Separator)) {
		t.Fatalf("TMPDIR = %q, want a directory inside the workspace %s", tmpdir, ws)
	}
	if fi, err := os.Stat(tmpdir); err != nil || !fi.IsDir() {
		t.Fatalf("TMPDIR %s does not exist, so every mktemp would fail: %v", tmpdir, err)
	}
}

// Toolchain caches (Go, XDG, pip, uv, npm) default to $HOME/Library/Caches or $HOME/.cache,
// which the sandbox blocks. Redirecting them under <workspace>/.tmp/cache lets `go test`
// and package tools run inside the sandbox without widening writable roots.
func TestBashTool_ConfinedCommandGetsPrivateCacheDirs(t *testing.T) {
	stubConfiner(t, nil)
	ws := t.TempDir()
	r := &envRunner{}
	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"true"}`, &Context{Workspace: ws, Runner: r}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := map[string]string{}
	for _, kv := range r.env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			got[k] = v
		}
	}
	wantPrefix := filepath.Join(ws, bashTmpDirName, "cache")
	for _, key := range []string{"GOCACHE", "XDG_CACHE_HOME", "PIP_CACHE_DIR", "UV_CACHE_DIR", "npm_config_cache"} {
		val := got[key]
		if val == "" || (val != wantPrefix && !strings.HasPrefix(val, wantPrefix+string(filepath.Separator))) {
			t.Errorf("%s = %q, want under %s", key, val, wantPrefix)
		}
	}
	if fi, err := os.Stat(wantPrefix); err != nil || !fi.IsDir() {
		t.Fatalf("cache root %s does not exist: %v", wantPrefix, err)
	}
}

// Fail closed: if the command cannot be confined it does not run. Running it anyway is the
// silent downgrade this change exists to remove.
func TestBashTool_RefusesWhenConfinementFails(t *testing.T) {
	stubConfiner(t, errors.New("sandbox-exec not found"))
	r := &envRunner{}
	_, err := (&BashTool{}).Execute(context.Background(), `{"command":"echo hi"}`, &Context{Workspace: t.TempDir(), Runner: r})
	if err == nil {
		t.Fatal("bash ran although confinement failed")
	}
	if !strings.Contains(err.Error(), "sandbox-exec not found") {
		t.Errorf("the refusal must carry the cause so the model and the operator see the blocker: %v", err)
	}
	if r.calls != 0 {
		t.Fatalf("the runner was called %d times after a confinement failure", r.calls)
	}
}

// The opt-out is an explicit operator decision (sandbox.confine_bash = false), and it must be
// honoured exactly: no confiner, no rewritten env.
func TestBashTool_UnconfinedOptOut(t *testing.T) {
	calls := stubConfiner(t, nil)
	r := &envRunner{}
	tctx := &Context{Workspace: t.TempDir(), BashUnconfined: true, Runner: r}
	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"echo hi"}`, tctx); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(*calls) != 0 || r.name == "confiner" {
		t.Fatalf("an opted-out command was confined anyway")
	}
}
