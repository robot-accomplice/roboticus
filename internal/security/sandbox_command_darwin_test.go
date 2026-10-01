//go:build darwin

package security

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runConfined runs a shell script under ConfineCommand with the given writable roots.
func runConfined(t *testing.T, roots []string, script string) (string, error) {
	t.Helper()
	name, args, env, err := ConfineCommand("/bin/sh", []string{"-c", script}, os.Environ(), roots)
	if err != nil {
		t.Fatalf("ConfineCommand: %v", err)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = env
	out, runErr := cmd.CombinedOutput()
	return string(out), runErr
}

// The 2026-09-30 soak lost its instance home to a model-written `rm -rf` run from the agent
// workspace. The home is the workspace's PARENT, so the property that matters is that a confined
// command cannot delete a sibling of its writable root, even through a relative path.
func TestConfineCommand_DarwinDeniesWritesOutsideRoots(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, "kopos.toml")
	if err := os.WriteFile(config, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runConfined(t, []string{workspace},
		"cd "+workspace+" && rm -rf ../kopos.toml ../*; echo ok > inside.txt")
	if err != nil {
		t.Fatalf("confined shell failed to run: %v\n%s", err, out)
	}
	if _, err := os.Stat(workspace); err != nil {
		t.Errorf("rm -rf ../* deleted the writable root itself: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(workspace, "inside.txt")); err != nil {
		t.Errorf("a write INSIDE the root must succeed, or the confinement just breaks bash: %v", err)
	}
	if _, err := os.Stat(config); err != nil {
		t.Errorf("the sibling config survived nothing: rm -rf ../* deleted it through the sandbox: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Operation not permitted") {
		t.Errorf("expected the denial to be visible to the caller, got:\n%s", out)
	}
}

// 2026-09-15: a soak cron turn ran `rm -rf /tmp/* /var/tmp/*` successfully on the host. /tmp is
// not a writable root unless the caller names it.
func TestConfineCommand_DarwinDeniesSharedTmp(t *testing.T) {
	workspace := t.TempDir()
	// /tmp is a symlink to /private/tmp; the profile must match the resolved path or this passes
	// for the wrong reason.
	probe := filepath.Join("/tmp", "kopos-confine-probe-"+filepath.Base(workspace))
	t.Cleanup(func() { _ = os.Remove(probe) })

	out, _ := runConfined(t, []string{workspace}, "echo x > "+probe)
	if _, err := os.Stat(probe); err == nil {
		t.Fatalf("a confined command wrote to the shared /tmp:\n%s", out)
	}
}

// Seatbelt matches RESOLVED paths. macOS temp dirs live under /var -> /private/var, so a root
// passed unresolved would deny every write inside it, and bash would fail on its own workspace.
func TestConfineCommand_DarwinResolvesSymlinkedRoots(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "ws-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	out, err := runConfined(t, []string{link}, "echo ok > "+filepath.Join(link, "f.txt"))
	if err != nil {
		t.Fatalf("write through a symlinked root was denied: %v\n%s", err, out)
	}
}

// A root is spliced into an SBPL string literal. A quote in a directory name must not end the
// literal early and let the rest of the name rewrite the policy.
func TestConfineCommand_DarwinEscapesRootInProfile(t *testing.T) {
	base := t.TempDir()
	odd := filepath.Join(base, `we"ird\dir`)
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runConfined(t, []string{odd}, "cd '"+odd+"' && echo ok > f.txt")
	if err != nil {
		t.Fatalf("write inside a root whose name contains a quote was denied: %v\n%s", err, out)
	}
	sibling := filepath.Join(base, "sibling.txt")
	out, _ = runConfined(t, []string{odd}, "echo x > '"+sibling+"'")
	if _, err := os.Stat(sibling); err == nil {
		t.Fatalf("the escaped profile granted writes outside the root:\n%s", out)
	}
}

// A confined command with no usable root must be refused, not run with an empty allowlist that
// looks like confinement and denies everything, or silently run open.
func TestConfineCommand_RefusesWithoutRoots(t *testing.T) {
	if _, _, _, err := ConfineCommand("/bin/sh", []string{"-c", "true"}, nil, nil); err == nil {
		t.Fatal("ConfineCommand accepted zero writable roots")
	}
	if _, _, _, err := ConfineCommand("/bin/sh", []string{"-c", "true"}, nil,
		[]string{filepath.Join(t.TempDir(), "does-not-exist")}); err == nil {
		t.Fatal("ConfineCommand accepted only nonexistent roots")
	}
}
