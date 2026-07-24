package audiocapture

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mediadevices"
)

// TestStreamResolvesBundledRuntimeFromConfigDir pins that the audiocapture
// provider threads core.ConfigDir() into the shared ffmpeg resolver, so the
// bundled ffmpeg `roboticus upgrade` provisions is honored here exactly as it
// is at the camera, voice, and mechanic layers. PATH is deliberately empty and
// the provider's ExecutablePath is unset: the ONLY way Stream can resolve an
// ffmpeg is the ConfigDir-based bundled lookup. Drop that wiring (call
// ResolveFFmpeg with "" instead of core.ConfigDir()) and the resolver falls
// straight through to the empty PATH and fails with FailureUnavailable, which
// is the mutation this test exists to redden.
func TestStreamResolvesBundledRuntimeFromConfigDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bundled ffmpeg stand-in requires a POSIX shell")
	}
	t.Setenv("PATH", t.TempDir())
	dir := isolateBundledFFmpegDir(t)
	writeBundledFFmpeg(t, dir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := (&FFmpegAVFoundationProvider{}).Stream(ctx, StreamOptions{})
	if err != nil {
		t.Fatalf("Stream() with a bundled ffmpeg under ConfigDir error = %v, want it resolved via core.ConfigDir()", err)
	}
	if ch == nil {
		t.Fatal("Stream() returned a nil channel despite a resolvable bundled ffmpeg")
	}
}

// isolateBundledFFmpegDir points core.ConfigDir at an empty temp dir for the
// duration of a test and returns that dir, so a box that had run
// `roboticus upgrade` does not carry its real ~/.roboticus/ffmpeg into these
// unit tests. It mirrors the sibling camera package helper of the same name.
func isolateBundledFFmpegDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	core.SetConfigFilePathOverride(filepath.Join(dir, "roboticus.toml"))
	t.Cleanup(func() { core.SetConfigFilePathOverride("") })
	return dir
}

// writeBundledFFmpeg installs a no-op POSIX shell script at the bundled ffmpeg
// location under runtimeDir, standing in for the binary the release ships.
func writeBundledFFmpeg(t *testing.T, runtimeDir string) {
	t.Helper()
	bundled := mediadevices.BundledFFmpegPath(runtimeDir)
	if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
		t.Fatalf("create bundled ffmpeg dir: %v", err)
	}
	if err := os.WriteFile(bundled, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write bundled ffmpeg executable: %v", err)
	}
}
