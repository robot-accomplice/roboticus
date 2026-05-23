package testutil

import (
	"os"
	"runtime"
	"testing"
)

func SetHome(t testing.TB, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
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
