package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"roboticus/internal/core"
)

// SetHome redirects the user home directory for the duration of the test, on every OS.
//
// This is the ONLY supported way for a test to redirect home. Setting HOME by hand is a silent
// no-op on Windows (core.homeDir reads USERPROFILE there), so a test that hand-rolls
// t.Setenv("HOME", ...) keeps resolving the REAL user home and its writes land on the developer's
// live ~/.roboticus -- config, wallet, keystore, state.db. That is how `go test ./internal/core/`
// destroyed an operator's config on 2026-07-16. TestHomeIsolationIsCentralized enforces this.
//
// It sets both halves deliberately:
//   - core.SetHomeDirOverride is authoritative for THIS process, and is platform-agnostic.
//   - HOME/USERPROFILE are still exported so CHILD processes (go run, the daemon, launchctl) that
//     resolve their own home inherit the redirect. The override does not cross a process boundary.
func SetHome(t testing.TB, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	previous := core.SetHomeDirOverride(home)
	t.Cleanup(func() { core.SetHomeDirOverride(previous) })
}

func WriteTOML(t testing.TB, path string, value any, perm os.FileMode) {
	t.Helper()
	data, err := toml.Marshal(value)
	if err != nil {
		t.Fatalf("marshal TOML fixture: %v", err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatalf("write TOML fixture %s: %v", path, err)
	}
}

func PathOutsideRoot(t testing.TB, root string, elems ...string) string {
	t.Helper()
	volume := filepath.VolumeName(root)
	base := string(filepath.Separator)
	if volume != "" {
		base = volume + string(filepath.Separator)
	}
	if len(elems) == 0 {
		elems = []string{"roboticus-outside"}
	}
	parts := append([]string{base}, elems...)
	return filepath.Join(parts...)
}

func AssertPrivateFileMode(t testing.TB, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		// Windows exposes access control through ACLs, not POSIX owner/group/other bits.
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("%s mode = %o; want 0600", path, got)
	}
}

func AssertExecutableFileMode(t testing.TB, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Fatalf("%s mode = %o; want executable 0755", path, got)
	}
}
