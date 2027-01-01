package tools

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// hasEnvName reports whether a KEY=VALUE list sets name.
func hasEnvName(env []string, name string) bool {
	return slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
}

// ROBOTICUS_MASTER_KEY decrypts the keystore. A prompt-injected `env` in bash must not print it, so
// the child environment is the allowlist, not a copy of the daemon's (KOP-313).
func TestBashTool_ConfinedEnvHasNoSecrets(t *testing.T) {
	stubConfiner(t, nil)
	t.Setenv("ROBOTICUS_MASTER_KEY", "k")
	t.Setenv("OPENAI_API_KEY", "x")
	r := &envRunner{}
	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"env"}`, &Context{Workspace: t.TempDir(), Runner: r}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, name := range []string{"ROBOTICUS_MASTER_KEY", "OPENAI_API_KEY"} {
		if hasEnvName(r.env, name) {
			t.Errorf("%s reached the bash child: %v", name, r.env)
		}
	}
	if !hasEnvName(r.env, "PATH") {
		t.Errorf("PATH must stay, or no command resolves: %v", r.env)
	}
}

// The confinement opt-out drops the filesystem rules only. It does not hand the daemon's
// secrets to the shell: a nil env would make the runner inherit the whole parent environment.
func TestBashTool_UnconfinedEnvHasNoSecrets(t *testing.T) {
	stubConfiner(t, nil)
	t.Setenv("ROBOTICUS_MASTER_KEY", "k")
	r := &envRunner{}
	tctx := &Context{Workspace: t.TempDir(), BashUnconfined: true, Runner: r}
	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"env"}`, tctx); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if r.env == nil || hasEnvName(r.env, "ROBOTICUS_MASTER_KEY") {
		t.Fatalf("the unconfined bash child inherits the daemon env: %v", r.env)
	}
}

// sandbox.env_passthrough is the operator's opt-in, for example GITHUB_TOKEN so `gh` works.
func TestBashTool_PassthroughNameArrives(t *testing.T) {
	stubConfiner(t, nil)
	t.Setenv("GITHUB_TOKEN", "ghp_x")
	r := &envRunner{}
	tctx := &Context{Workspace: t.TempDir(), BashEnvPassthrough: []string{"GITHUB_TOKEN"}, Runner: r}
	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"gh auth status"}`, tctx); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !slices.Contains(r.env, "GITHUB_TOKEN=ghp_x") {
		t.Fatalf("the listed passthrough did not arrive: %v", r.env)
	}
}

// The keystore and the database paths reach the confiner, which denies reads of them.
func TestBashTool_ProtectedPathsReachTheConfiner(t *testing.T) {
	calls := stubConfiner(t, nil)
	protected := []string{"/inst/keystore.enc", "/inst/state.db"}
	tctx := &Context{Workspace: t.TempDir(), ProtectedPaths: protected, Runner: &envRunner{}}
	if _, err := (&BashTool{}).Execute(context.Background(), `{"command":"true"}`, tctx); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(*calls) != 1 || !slices.Equal((*calls)[0].protected, protected) {
		t.Fatalf("confiner calls = %+v, want protected %v", *calls, protected)
	}
}
