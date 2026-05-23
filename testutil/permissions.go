package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func SetHome(t testing.TB, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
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
