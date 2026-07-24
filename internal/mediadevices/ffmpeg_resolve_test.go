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
//
// Piece C adds a bundled ffmpeg runtime between the configured path and PATH:
// the precedence is configured (operator override) > bundled runtime binary >
// PATH > actionable install error. The bundled tests below pin that a
// configured ffmpeg still wins (bundling does not seize control) and that an
// installed bundled binary is preferred over one merely on PATH.
func TestResolveFFmpegConfiguredPathThatExists(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "my-ffmpeg")
	writeExecutable(t, exe)

	got, err := ResolveFFmpeg(exe, "")
	if err != nil {
		t.Fatalf("ResolveFFmpeg(%q) error = %v, want nil", exe, err)
	}
	if got != exe {
		t.Fatalf("ResolveFFmpeg(%q) = %q, want %q", exe, got, exe)
	}
}

func TestResolveFFmpegConfiguredPathMissingNamesThePath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-ffmpeg")

	_, err := ResolveFFmpeg(missing, "")
	if err == nil {
		t.Fatalf("ResolveFFmpeg(%q) error = nil, want error naming the missing path", missing)
	}
	if !strings.Contains(err.Error(), missing) {
		t.Fatalf("ResolveFFmpeg(%q) error = %q, want it to name the configured path", missing, err.Error())
	}
}

func TestResolveFFmpegEmptyConfiguredFallsBackToPATH(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "ffmpeg")
	writeExecutable(t, exe)
	t.Setenv("PATH", dir)

	got, err := ResolveFFmpeg("", t.TempDir())
	if err != nil {
		t.Fatalf("ResolveFFmpeg(\"\") error = %v, want nil", err)
	}
	if got != exe {
		t.Fatalf("ResolveFFmpeg(\"\") = %q, want %q (from PATH)", got, exe)
	}
}

func TestResolveFFmpegAbsentFromPATHNamesInstallCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := ResolveFFmpeg("", t.TempDir())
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

// TestResolveFFmpegConfiguredWinsOverBundled pins that an operator's own
// configured ffmpeg is used even when a bundled runtime binary is present.
// Bundling is additive; it must never seize control from an explicit override.
func TestResolveFFmpegConfiguredWinsOverBundled(t *testing.T) {
	configuredDir := t.TempDir()
	configured := filepath.Join(configuredDir, "my-ffmpeg")
	writeExecutable(t, configured)

	runtimeDir := t.TempDir()
	writeExecutable(t, BundledFFmpegPath(runtimeDir))

	got, err := ResolveFFmpeg(configured, runtimeDir)
	if err != nil {
		t.Fatalf("ResolveFFmpeg(%q, bundled) error = %v, want nil", configured, err)
	}
	if got != configured {
		t.Fatalf("ResolveFFmpeg = %q, want the configured path %q to win over the bundled binary", got, configured)
	}
}

// TestResolveFFmpegBundledPreferredOverPATH pins that with no configured path,
// an installed bundled ffmpeg is returned before one merely on PATH, so the
// turnkey provisioned binary is what runs on a box that has both.
func TestResolveFFmpegBundledPreferredOverPATH(t *testing.T) {
	pathDir := t.TempDir()
	writeExecutable(t, filepath.Join(pathDir, "ffmpeg"))
	t.Setenv("PATH", pathDir)

	runtimeDir := t.TempDir()
	bundled := BundledFFmpegPath(runtimeDir)
	writeExecutable(t, bundled)

	got, err := ResolveFFmpeg("", runtimeDir)
	if err != nil {
		t.Fatalf("ResolveFFmpeg(\"\", bundled) error = %v, want nil", err)
	}
	if got != bundled {
		t.Fatalf("ResolveFFmpeg = %q, want the bundled binary %q to be preferred over PATH", got, bundled)
	}
}

// TestResolveFFmpegNoBundledFallsBackToPATH pins that an empty runtime dir (no
// bundled binary installed yet) falls through to PATH rather than erroring.
func TestResolveFFmpegNoBundledFallsBackToPATH(t *testing.T) {
	pathDir := t.TempDir()
	exe := filepath.Join(pathDir, "ffmpeg")
	writeExecutable(t, exe)
	t.Setenv("PATH", pathDir)

	got, err := ResolveFFmpeg("", t.TempDir())
	if err != nil {
		t.Fatalf("ResolveFFmpeg(\"\", empty-runtime) error = %v, want nil", err)
	}
	if got != exe {
		t.Fatalf("ResolveFFmpeg = %q, want PATH binary %q when no bundled binary is installed", got, exe)
	}
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %q: %v", path, err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write executable %q: %v", path, err)
	}
}
