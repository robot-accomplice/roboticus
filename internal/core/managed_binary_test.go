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

// ManagedBinaryPath is the TRUSTED resolver: the symlink-resolved current executable,
// never the (user-writable, advisory) marker. This is what closes the trust boundary.
func TestManagedBinaryPath_ResolvesExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "actual")
	writeTestFile(t, exe, "x")
	want, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	got := managedBinaryPath(func() (string, error) { return exe, nil })
	if got != want {
		t.Fatalf("want symlink-resolved exe %s got %s", want, got)
	}
}

// os.Executable() error (near-impossible) must yield "" so the caller leaves the path
// unset and surfaces it, never a silently-reinterpreted empty value.
func TestManagedBinaryPath_ExecErrorYieldsEmpty(t *testing.T) {
	got := managedBinaryPath(func() (string, error) { return "", errors.New("no executable") })
	if got != "" {
		t.Fatalf("exec error must yield empty, got %q", got)
	}
}

// The marker (RecordedInstallPath) is advisory but strictly validated: a valid absolute
// path to a real regular file is returned symlink-resolved.
func TestReadInstallMarker_ValidAbsoluteFile(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "roboticus")
	writeTestFile(t, bin, "x")
	marker := filepath.Join(dir, "install_path.json")
	writeTestFile(t, marker, `{"path":`+strconv.Quote(bin)+`}`)
	want, _ := filepath.EvalSymlinks(bin)

	if got := readInstallMarker(marker); got != want {
		t.Fatalf("valid marker: want %s got %s", want, got)
	}
}

// Each rejection guard is load-bearing: a relative path breaks when the service runs
// from "/", a directory can't be executed, a stale path would strand a caller, and
// malformed/empty JSON must not crash or return garbage — all fall back to "".
func TestReadInstallMarker_RejectsBadMarkers(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "adir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"relative":  `{"path":"relative/roboticus"}`,
		"directory": `{"path":` + strconv.Quote(sub) + `}`,
		"stale":     `{"path":"/does/not/exist/roboticus"}`,
		"malformed": `{not valid json`,
		"empty":     `{"path":""}`,
	}
	for name, body := range cases {
		marker := filepath.Join(dir, name+".json")
		writeTestFile(t, marker, body)
		if got := readInstallMarker(marker); got != "" {
			t.Fatalf("%s marker must be rejected, got %q", name, got)
		}
	}
}

func TestReadInstallMarker_AbsentReturnsEmpty(t *testing.T) {
	if got := readInstallMarker(filepath.Join(t.TempDir(), "absent.json")); got != "" {
		t.Fatalf("absent marker must yield empty, got %q", got)
	}
}
