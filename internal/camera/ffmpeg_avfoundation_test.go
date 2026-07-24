package camera

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mediadevices"
)

// isolateBundledFFmpegDir points core.ConfigDir at an empty temp dir for the
// duration of a test and returns that dir. mediadevices.ResolveFFmpeg now
// prefers a bundled ffmpeg under ConfigDir before PATH, so without this a box
// that had run `roboticus upgrade` would carry its real ~/.roboticus/ffmpeg
// into these unit tests and the absence assertions would flake. It mirrors the
// isolation the sibling mechanic capability test applies for the same reason.
func isolateBundledFFmpegDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	core.SetConfigFilePathOverride(filepath.Join(dir, "roboticus.toml"))
	t.Cleanup(func() { core.SetConfigFilePathOverride("") })
	return dir
}

// These tests pin that the camera ffmpeg AVFoundation provider resolves its
// executable through the shared mediadevices.ResolveFFmpeg resolver instead
// of carrying its own private copy. A missing ffmpeg used to be a bare dead
// end ("ffmpeg executable not found on PATH") with no way forward for the
// operator; the shared resolver names an install command instead. The
// camera-specific FailureUnavailable classification must still be present
// on the returned error so existing callers that switch on it are unaffected.
func TestNewFFmpegAVFoundationProviderAbsentFromPATHNamesInstallCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	isolateBundledFFmpegDir(t)

	_, err := NewFFmpegAVFoundationProvider(FFmpegAVFoundationConfig{})
	if err == nil {
		t.Fatalf("NewFFmpegAVFoundationProvider() error = nil, want an actionable error")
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

	var camErr *Error
	if !errors.As(err, &camErr) {
		t.Fatalf("error = %v, want it classified as a camera *Error", err)
	}
	if camErr.Class != FailureUnavailable {
		t.Fatalf("error class = %q, want %q", camErr.Class, FailureUnavailable)
	}
}

// TestNewFFmpegAVFoundationProviderResolvesBundledRuntimeFromConfigDir pins that
// the camera provider actually threads core.ConfigDir() into the shared resolver,
// so the bundled ffmpeg `roboticus upgrade` provisions is honored here exactly as
// it is at the voice and mechanic layers. PATH is deliberately empty: the ONLY way
// construction can succeed is the ConfigDir-based bundled lookup. Drop that wiring
// (call ResolveFFmpeg with "" instead of core.ConfigDir()) and the resolver falls
// straight through to the empty PATH and fails - which is the mutation this test
// exists to redden.
func TestNewFFmpegAVFoundationProviderResolvesBundledRuntimeFromConfigDir(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := isolateBundledFFmpegDir(t)

	bundled := mediadevices.BundledFFmpegPath(dir)
	if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
		t.Fatalf("create bundled ffmpeg dir: %v", err)
	}
	if err := os.WriteFile(bundled, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write bundled ffmpeg executable: %v", err)
	}

	if _, err := NewFFmpegAVFoundationProvider(FFmpegAVFoundationConfig{}); err != nil {
		t.Fatalf("NewFFmpegAVFoundationProvider() with a bundled ffmpeg under ConfigDir error = %v, want it resolved via core.ConfigDir()", err)
	}
}
