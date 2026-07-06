package core

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// A present, valid marker pointing at a real binary must win over os.Executable —
// that is the whole point of F10: the service/updater/installers agree on ONE path.
func TestManagedBinaryPath_MarkerPresentWins(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "roboticus")
	writeTestFile(t, bin, "x")
	marker := filepath.Join(dir, "install_path.json")
	writeTestFile(t, marker, `{"path":`+strconv.Quote(bin)+`}`)
	want, _ := filepath.EvalSymlinks(bin) // marker path is symlink-resolved to the real file

	got := managedBinaryPath(marker, func() (string, error) { return "/must/not/be/used", nil })
	if got != want {
		t.Fatalf("marker should win (resolved): want %s got %s", want, got)
	}
}

// os.Executable() error (near-impossible) must yield "" so the caller leaves the path
// unset and surfaces it — never a silently-reinterpreted empty Executable.
func TestManagedBinaryPath_ExecErrorYieldsEmpty(t *testing.T) {
	got := managedBinaryPath(filepath.Join(t.TempDir(), "absent.json"), func() (string, error) {
		return "", errors.New("no executable")
	})
	if got != "" {
		t.Fatalf("exec error must yield empty, got %q", got)
	}
}

// A relative marker path resolves against the installer's cwd but breaks when the
// service runs from "/", so it must be rejected in favor of the fallback.
func TestManagedBinaryPath_RelativeMarkerFallsBack(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "actual")
	writeTestFile(t, exe, "x")
	want, _ := filepath.EvalSymlinks(exe)
	marker := filepath.Join(dir, "install_path.json")
	writeTestFile(t, marker, `{"path":"relative/roboticus"}`)

	got := managedBinaryPath(marker, func() (string, error) { return exe, nil })
	if got != want {
		t.Fatalf("relative marker must fall back: want %s got %s", want, got)
	}
}

// A marker pointing at a directory passes a bare existence check but can't be executed,
// so it must be rejected in favor of the fallback.
func TestManagedBinaryPath_DirectoryMarkerFallsBack(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "actual")
	writeTestFile(t, exe, "x")
	want, _ := filepath.EvalSymlinks(exe)
	subdir := filepath.Join(dir, "adir")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "install_path.json")
	writeTestFile(t, marker, `{"path":`+strconv.Quote(subdir)+`}`)

	got := managedBinaryPath(marker, func() (string, error) { return exe, nil })
	if got != want {
		t.Fatalf("directory marker must fall back: want %s got %s", want, got)
	}
}

// No marker → fall back to the symlink-resolved current executable, i.e. identical
// behavior to today on a marker-less install (backward compatibility).
func TestManagedBinaryPath_NoMarkerFallsBackToExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "actual")
	writeTestFile(t, exe, "x")
	want, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}

	got := managedBinaryPath(filepath.Join(dir, "absent.json"), func() (string, error) { return exe, nil })
	if got != want {
		t.Fatalf("want symlink-resolved exe %s got %s", want, got)
	}
}

// A stale marker (points at a removed binary) must NOT win — it falls back, so a
// deleted install location can't strand the service on a nonexistent path.
func TestManagedBinaryPath_StaleMarkerFallsBack(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "actual")
	writeTestFile(t, exe, "x")
	want, _ := filepath.EvalSymlinks(exe)
	marker := filepath.Join(dir, "install_path.json")
	writeTestFile(t, marker, `{"path":"/does/not/exist/roboticus"}`)

	got := managedBinaryPath(marker, func() (string, error) { return exe, nil })
	if got != want {
		t.Fatalf("stale marker should fall back: want %s got %s", want, got)
	}
}

// A malformed marker file must fall back rather than crash or return garbage.
func TestManagedBinaryPath_MalformedMarkerFallsBack(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "actual")
	writeTestFile(t, exe, "x")
	want, _ := filepath.EvalSymlinks(exe)
	marker := filepath.Join(dir, "install_path.json")
	writeTestFile(t, marker, `{not valid json`)

	got := managedBinaryPath(marker, func() (string, error) { return exe, nil })
	if got != want {
		t.Fatalf("malformed marker should fall back: want %s got %s", want, got)
	}
}
