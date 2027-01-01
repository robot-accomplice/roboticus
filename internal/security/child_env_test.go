package security

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// envNames returns the names in a KEY=VALUE list.
func envNames(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		out = append(out, name)
	}
	return out
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = prev })
	return &buf
}

// ROBOTICUS_MASTER_KEY opens the keystore that holds every credential of the instance. A bash command,
// a plugin script or an MCP server that inherits it can print it, so the child environment is
// built from an allowlist and the parent's environment is never copied whole (KOP-313).
func TestChildEnv_KeepsOnlyTheAllowlist(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin", "HOME=/h", "USER=u", "LANG=C", "TERM=xterm", "SHELL=/bin/sh", "TMPDIR=/t",
		"ROBOTICUS_MASTER_KEY=k", "ROBOTICUS_CONFIG=/c", "OPENAI_API_KEY=x", "GITHUB_TOKEN=x",
		"AWS_SECRET_ACCESS_KEY=x", "DB_PASSWORD=x", "EDITOR=vim",
	}
	got := envNames(ChildEnv(parent, nil))
	slices.Sort(got)
	want := []string{"HOME", "LANG", "PATH", "SHELL", "TERM", "TMPDIR", "USER"}
	if !slices.Equal(got, want) {
		t.Fatalf("child env names = %v, want exactly %v", got, want)
	}
}

// An allowlisted name the parent does not have is absent, not set to "". An empty HOME or PATH
// changes how a shell behaves; an unset one keeps the shell's own default.
func TestChildEnv_OmitsUnsetAllowlistNames(t *testing.T) {
	got := ChildEnv([]string{"PATH=/usr/bin"}, nil)
	if !slices.Equal(got, []string{"PATH=/usr/bin"}) {
		t.Fatalf("child env = %v, want only PATH", got)
	}
}

// The operator's passthrough list is the explicit opt-in. A listed credential such as GITHUB_TOKEN
// arrives even though its name matches the secret patterns, so `gh` can work in bash (decision
// 2026-12-01, option A). Each passed name is logged so an audit can see which secrets left.
func TestChildEnv_PassthroughOverridesSecretPatternsAndIsLogged(t *testing.T) {
	buf := captureLog(t)
	parent := []string{"PATH=/usr/bin", "GITHUB_TOKEN=ghp_x", "EDITOR=vim", "OTHER=y"}
	got := ChildEnv(parent, []string{"GITHUB_TOKEN", "EDITOR"})

	for _, want := range []string{"GITHUB_TOKEN=ghp_x", "EDITOR=vim"} {
		if !slices.Contains(got, want) {
			t.Errorf("passthrough %s did not arrive: %v", want, got)
		}
	}
	if slices.Contains(envNames(got), "OTHER") {
		t.Errorf("an unlisted name arrived: %v", got)
	}
	logged := buf.String()
	for _, name := range []string{"GITHUB_TOKEN", "EDITOR"} {
		if !strings.Contains(logged, `"name":"`+name+`"`) {
			t.Errorf("passthrough of %s was not logged:\n%s", name, logged)
		}
	}
	if strings.Contains(logged, "ghp_x") {
		t.Errorf("the log holds a passed VALUE; it must name the variable only:\n%s", logged)
	}
}

// ROBOTICUS_* never passes, even when listed: ROBOTICUS_MASTER_KEY decrypts the whole keystore, so no
// configuration may hand it to a child. The refusal is logged so the operator sees why.
func TestChildEnv_PassthroughNeverPassesKoposNames(t *testing.T) {
	buf := captureLog(t)
	got := ChildEnv([]string{"ROBOTICUS_MASTER_KEY=k"}, []string{"ROBOTICUS_MASTER_KEY"})
	if len(got) != 0 {
		t.Fatalf("ROBOTICUS_MASTER_KEY reached the child through passthrough: %v", got)
	}
	if !strings.Contains(buf.String(), "ROBOTICUS_MASTER_KEY") {
		t.Errorf("the refused passthrough was not logged:\n%s", buf.String())
	}
}

// A listed name the parent does not have is skipped silently: there is nothing to pass.
func TestChildEnv_PassthroughOfUnsetNameAddsNothing(t *testing.T) {
	if got := ChildEnv(nil, []string{"GITHUB_TOKEN"}); len(got) != 0 {
		t.Fatalf("child env = %v, want empty", got)
	}
}
