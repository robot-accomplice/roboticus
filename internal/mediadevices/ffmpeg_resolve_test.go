package mediadevices

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ResolveFFmpeg is the single shared resolver for locating the ffmpeg
// executable. It used to be duplicated as a private resolver in both
// mediadevices and voice, and the PATH-miss case used to be a dead end
// ("ffmpeg executable not found on PATH") with no way forward for the
// operator. These tests pin both the resolution order and the actionable
// error content so neither regresses back to a duplicate or a bare
// dead-end message.
func TestResolveFFmpegConfiguredPathThatExists(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "my-ffmpeg")
	writeExecutable(t, exe)

	got, err := ResolveFFmpeg(exe)
	if err != nil {
		t.Fatalf("ResolveFFmpeg(%q) error = %v, want nil", exe, err)
	}
	if got != exe {
		t.Fatalf("ResolveFFmpeg(%q) = %q, want %q", exe, got, exe)
	}
}

func TestResolveFFmpegConfiguredPathMissingNamesThePath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-ffmpeg")

	_, err := ResolveFFmpeg(missing)
	if err == nil {
		t.Fatalf("ResolveFFmpeg(%q) error = nil, want error naming the missing path", missing)
	}
	if !strings.Contains(err.Error(), missing) {
		t.Fatalf("ResolveFFmpeg(%q) error = %q, want it to name the configured path", missing, err.Error())
	}
}

func TestResolveFFmpegEmptyConfiguredFallsBackToPATH(t *testing.T) {
	dir := t.TempDir()
	// The fixture has to be named the way the PLATFORM names an executable. exec.LookPath resolves
	// a bare name through PATHEXT on Windows, so a file called plain "ffmpeg" is not executable
	// there and the resolver is right to refuse it -- this test was asserting a Unix filename, not
	// the resolution order it exists to pin. The configured-path case above does not go through
	// PATHEXT and is unaffected, which is why it kept passing on Windows while this one did not.
	exe := filepath.Join(dir, ffmpegBinary)
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	writeExecutable(t, exe)
	t.Setenv("PATH", dir)

	got, err := ResolveFFmpeg("")
	if err != nil {
		t.Fatalf("ResolveFFmpeg(\"\") error = %v, want nil", err)
	}
	if got != exe {
		t.Fatalf("ResolveFFmpeg(\"\") = %q, want %q (from PATH)", got, exe)
	}
}

func TestResolveFFmpegAbsentFromPATHNamesInstallCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := ResolveFFmpeg("")
	if err == nil {
		t.Fatalf("ResolveFFmpeg(\"\") error = nil, want an actionable error")
	}
	msg := err.Error()
	if strings.Contains(msg, "not found on PATH") && !strings.Contains(msg, "install") {
		t.Fatalf("error = %q is the bare dead-end message this task removes; it must name an install command", msg)
	}
	if runtime.GOOS == "darwin" {
		if !strings.Contains(msg, "brew install ffmpeg") {
			t.Fatalf("error = %q, want it to name %q on darwin", msg, "brew install ffmpeg")
		}
	} else if !strings.Contains(msg, "install ffmpeg") {
		t.Fatalf("error = %q, want it to suggest installing ffmpeg", msg)
	}
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write executable %q: %v", path, err)
	}
}
