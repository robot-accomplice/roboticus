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
	name, args, env, err := ConfineCommand("/bin/sh", []string{"-c", script}, os.Environ(), roots, nil)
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
	config := filepath.Join(home, "roboticus.toml")
	if err := os.WriteFile(config, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runConfined(t, []string{workspace},
		"cd "+workspace+" && rm -rf ../roboticus.toml ../*; echo ok > inside.txt")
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
	probe := filepath.Join("/tmp", "roboticus-confine-probe-"+filepath.Base(workspace))
	t.Cleanup(func() { _ = os.Remove(probe) })

	out, _ := runConfined(t, []string{workspace}, "echo x > "+probe)
	if _, err := os.Stat(probe); err == nil {
		t.Fatalf("a confined command wrote to the shared /tmp:\n%s", out)
	}
}

// Seatbelt matches RESOLVED paths. macOS temp dirs live under /var -> /private/var, so a root
// passed unresolved would deny every write inside it, and bash would fail on its own workspace.
func TestConfineCommand_DarwinResolvesSymlinkedRoots(t *testing.T) {
	resolved := t.TempDir()
	link := filepath.Join(t.TempDir(), "ws-link")
	if err := os.Symlink(resolved, link); err != nil {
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
	if _, _, _, err := ConfineCommand("/bin/sh", []string{"-c", "true"}, nil, nil, nil); err == nil {
		t.Fatal("ConfineCommand accepted zero writable roots")
	}
	if _, _, _, err := ConfineCommand("/bin/sh", []string{"-c", "true"}, nil,
		[]string{filepath.Join(t.TempDir(), "does-not-exist")}, nil); err == nil {
		t.Fatal("ConfineCommand accepted only nonexistent roots")
	}
}

// runConfinedProtected runs a shell script under ConfineCommand with protected files.
func runConfinedProtected(t *testing.T, roots, protected []string, script string) (string, error) {
	t.Helper()
	name, args, env, err := ConfineCommand("/bin/sh", []string{"-c", script}, os.Environ(), roots, protected)
	if err != nil {
		t.Fatalf("ConfineCommand: %v", err)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = env
	out, runErr := cmd.CombinedOutput()
	return string(out), runErr
}

// protectedHome lays out an instance home: the keystore and the database beside the workspace,
// and an ordinary sibling file that must stay readable.
func protectedHome(t *testing.T) (ws, keystore, db, plain string) {
	t.Helper()
	home := t.TempDir()
	ws = filepath.Join(home, "workspace")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	keystore = filepath.Join(home, "keystore.enc")
	db = filepath.Join(home, "state.db")
	plain = filepath.Join(home, "notes.txt")
	for _, p := range []string{keystore, db, plain} {
		if err := os.WriteFile(p, []byte("SECRET-"+filepath.Base(p)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return ws, keystore, db, plain
}

// The keystore and the database hold every credential and every conversation of the instance. A
// confined command reads what it likes, so without a read deny a prompt-injected `cat` sends them
// to the model (KOP-313). The paths are passed unresolved: the temp home sits behind the
// /var -> /private/var link, and Seatbelt matches resolved paths.
func TestConfineCommand_DarwinDeniesReadOfProtectedFiles(t *testing.T) {
	ws, keystore, db, plain := protectedHome(t)
	protected := []string{keystore, db, db + "-wal"}

	for _, p := range []string{keystore, db} {
		out, _ := runConfinedProtected(t, []string{ws}, protected, "cat '"+p+"'")
		if strings.Contains(out, "SECRET-") {
			t.Errorf("a confined command read %s:\n%s", p, out)
		}
	}
	out, err := runConfinedProtected(t, []string{ws}, protected, "cat '"+plain+"'")
	if err != nil || !strings.Contains(out, "SECRET-notes.txt") {
		t.Errorf("an unprotected sibling must stay readable: %v\n%s", err, out)
	}
}

// A hard link or a symlink inside the workspace must not reopen the keystore under another name.
func TestConfineCommand_DarwinDeniesProtectedFileThroughLinks(t *testing.T) {
	ws, keystore, db, _ := protectedHome(t)
	protected := []string{keystore, db}
	out, _ := runConfinedProtected(t, []string{ws}, protected,
		"cd '"+ws+"' && ln '"+keystore+"' hard; ln -s '"+keystore+"' soft; cat hard soft")
	if strings.Contains(out, "SECRET-") {
		t.Fatalf("a link inside the workspace exposed the keystore:\n%s", out)
	}
}

// A write to a protected file inside a writable root is denied too: overwriting the keystore
// destroys every credential even if nothing is read.
func TestConfineCommand_DarwinDeniesWriteOfProtectedFileInsideRoot(t *testing.T) {
	ws, _, _, _ := protectedHome(t)
	inside := filepath.Join(ws, "keystore.enc")
	if err := os.WriteFile(inside, []byte("SECRET-inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := runConfinedProtected(t, []string{ws}, []string{inside}, "echo gone > '"+inside+"'; cat '"+inside+"'")
	if strings.Contains(out, "SECRET-") {
		t.Errorf("a protected file inside a writable root was readable:\n%s", out)
	}
	if b, _ := os.ReadFile(inside); string(b) != "SECRET-inside" {
		t.Errorf("a protected file inside a writable root was overwritten: %q", b)
	}
}

// Seatbelt matches the protected deny by path. If a confined command can rename a directory
// above the protected file, the file gets a new path that no rule names, and the command reads it
// there. Landlock gives those directories list-only access; on macOS every parent directory must
// refuse a rename. Ordinary work inside those directories must still succeed.
func TestConfineCommand_DarwinDeniesRenameOfProtectedFileParents(t *testing.T) {
	ws, _, _, _ := protectedHome(t)
	dir := filepath.Join(ws, "a", "b")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "keystore.enc")
	if err := os.WriteFile(secret, []byte("SECRET-moved"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runConfinedProtected(t, []string{ws}, []string{secret},
		"cd '"+ws+"' && touch a/new a/b/new && echo created")
	if err != nil || !strings.Contains(out, "created") {
		t.Errorf("a file beside the protected file must stay creatable: %v\n%s", err, out)
	}
	for _, script := range []string{
		"mv a/b a/c; cat a/c/keystore.enc",
		"mv a z; cat z/b/keystore.enc",
		"mkdir n; mv a n/; cat n/a/b/keystore.enc",
	} {
		out, _ = runConfinedProtected(t, []string{ws}, []string{secret}, "cd '"+ws+"' && "+script)
		if strings.Contains(out, "SECRET-") {
			t.Errorf("%q exposed the protected file:\n%s", script, out)
		}
	}
}
