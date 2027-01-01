//go:build linux

package security

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runConfinedLinux runs a shell script under ConfineCommand through the test shim.
func runConfinedLinux(t *testing.T, roots, protected []string, script string) string {
	t.Helper()
	name, args, env, err := ConfineCommand("/bin/sh", []string{"-c", script}, os.Environ(), roots, protected)
	if err != nil {
		t.Fatalf("ConfineCommand: %v", err)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = append(env, envShimMode+"=1")
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// linuxProtectedHome lays out an instance home outside /tmp with the keystore, the database and
// an ordinary file beside the workspace.
func linuxProtectedHome(t *testing.T) (ws, keystore, db, plain string) {
	t.Helper()
	home := outsidePolicyDir(t)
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

// KOP-313 under Landlock: the keystore and the database are unreadable, an ordinary sibling and
// the rest of the filesystem stay readable, and the workspace stays writable.
func TestConfineCommand_LinuxDeniesReadOfProtectedFiles(t *testing.T) {
	landlockAvailableForTest(t)
	ws, keystore, db, plain := linuxProtectedHome(t)
	protected := []string{keystore, db, db + "-wal"}

	for _, p := range []string{keystore, db} {
		if out := runConfinedLinux(t, []string{ws}, protected, "cat '"+p+"'"); strings.Contains(out, "SECRET-") {
			t.Errorf("a confined command read %s:\n%s", p, out)
		}
	}
	out := runConfinedLinux(t, []string{ws}, protected,
		"cat '"+plain+"' && cat /etc/hostname >/dev/null && echo ok > '"+filepath.Join(ws, "w.txt")+"' && echo DONE")
	if !strings.Contains(out, "SECRET-notes.txt") || !strings.Contains(out, "DONE") {
		t.Errorf("siblings, /etc and the workspace must stay usable:\n%s", out)
	}
}

// A WAL file created after the command starts lands in a directory that grants listing only, so
// the confined command cannot read it. This is the accepted limit of option A seen from the
// safe side: new entries beside a protected file are unreadable.
func TestConfineCommand_LinuxDeniesProtectedFileCreatedLater(t *testing.T) {
	landlockAvailableForTest(t)
	ws, keystore, db, _ := linuxProtectedHome(t)
	wal := db + "-wal"
	name, args, env, err := ConfineCommand("/bin/sh",
		[]string{"-c", "while [ ! -e '" + wal + "' ]; do sleep 0.05; done; cat '" + wal + "'"},
		os.Environ(), []string{ws}, []string{keystore, db, wal})
	if err != nil {
		t.Fatalf("ConfineCommand: %v", err)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = append(env, envShimMode+"=1")
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wal, []byte("SECRET-wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if strings.Contains(out.String(), "SECRET-") {
		t.Fatalf("a WAL file created after start was readable:\n%s", out.String())
	}
}

// A protected file inside a writable root stays unreadable and unwritable: Landlock unions
// rules, so a plain grant on the root would re-open it.
func TestConfineCommand_LinuxProtectsFileInsideWritableRoot(t *testing.T) {
	landlockAvailableForTest(t)
	ws, _, _, _ := linuxProtectedHome(t)
	inside := filepath.Join(ws, "keystore.enc")
	if err := os.WriteFile(inside, []byte("SECRET-inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := runConfinedLinux(t, []string{ws}, []string{inside}, "echo gone > '"+inside+"'; cat '"+inside+"'")
	if strings.Contains(out, "SECRET-") {
		t.Errorf("a protected file inside a writable root was readable:\n%s", out)
	}
	if b, _ := os.ReadFile(inside); string(b) != "SECRET-inside" {
		t.Errorf("a protected file inside a writable root was overwritten: %q", b)
	}
}

// The shim carries its policy in ROBOTICUS_SANDBOX_* variables. The target must not see them: the
// bash tool's contract is that `env` shows no ROBOTICUS_ name.
func TestConfineCommand_LinuxTargetSeesNoShimVariables(t *testing.T) {
	landlockAvailableForTest(t)
	ws, keystore, _, _ := linuxProtectedHome(t)
	out := runConfinedLinux(t, []string{ws}, []string{keystore}, "env")
	if strings.Contains(out, "ROBOTICUS_SANDBOX_") {
		t.Fatalf("the shim policy reached the target:\n%s", out)
	}
}
