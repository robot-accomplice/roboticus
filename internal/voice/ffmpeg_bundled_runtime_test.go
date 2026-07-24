package voice

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mediadevices"
)

// TestNewFFmpegAVFoundationRecorderResolvesBundledRuntimeFromConfigDir pins that
// the mac AVFoundation voice recorder threads core.ConfigDir() into the shared
// ffmpeg resolver. PATH is deliberately empty and ExecutablePath is unset, so
// the ONLY way construction can succeed is the ConfigDir-based bundled lookup.
// Drop that wiring (call ResolveFFmpeg with "" instead of core.ConfigDir()) and
// the resolver falls through to the empty PATH and construction fails - the
// mutation this test exists to redden.
func TestNewFFmpegAVFoundationRecorderResolvesBundledRuntimeFromConfigDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bundled ffmpeg stand-in requires a POSIX shell")
	}
	t.Setenv("PATH", t.TempDir())
	dir := isolateBundledFFmpegDir(t)
	writeBundledFFmpeg(t, dir, "#!/bin/sh\n")

	if _, err := NewFFmpegAVFoundationRecorder(FFmpegAVFoundationRecorderConfig{}); err != nil {
		t.Fatalf("NewFFmpegAVFoundationRecorder() with a bundled ffmpeg under ConfigDir error = %v, want it resolved via core.ConfigDir()", err)
	}
}

// TestTranscodeWhisperAudioResolvesBundledRuntimeFromConfigDir pins that whisper
// audio normalization threads core.ConfigDir() into the shared ffmpeg resolver,
// so voice notes in ogg/opus/mp3/webm can be transcoded on a box that has only
// the bundled ffmpeg. PATH is empty and the configured ffmpegPath is "", so the
// ONLY way transcoding can get past resolution is the ConfigDir-based bundled
// lookup. Drop that wiring and transcodeWhisperAudio returns FailureUnavailable
// before any audio moves - the mutation this test exists to redden. The bundled
// stand-in writes the requested output file so a successful resolution produces
// a real normalized result rather than a downstream ffmpeg failure.
func TestTranscodeWhisperAudioResolvesBundledRuntimeFromConfigDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bundled ffmpeg stand-in requires a POSIX shell")
	}
	t.Setenv("PATH", t.TempDir())
	dir := isolateBundledFFmpegDir(t)
	// The normalize argv ends with the output path; the stand-in writes a
	// non-empty payload there so transcodeWhisperAudio reads back real bytes.
	writeBundledFFmpeg(t, dir, "#!/bin/sh\nfor out; do :; done\nprintf 'RIFFWAVEdata' > \"$out\"\n")

	got, format, err := transcodeWhisperAudio(context.Background(), "", []byte("fake-ogg-container"), AudioOgg)
	if err != nil {
		t.Fatalf("transcodeWhisperAudio() with a bundled ffmpeg under ConfigDir error = %v, want it resolved via core.ConfigDir()", err)
	}
	if format != AudioWav {
		t.Fatalf("transcodeWhisperAudio() format = %q, want %q", format, AudioWav)
	}
	if len(got) == 0 {
		t.Fatal("transcodeWhisperAudio() returned empty audio despite a resolvable bundled ffmpeg")
	}
}

// isolateBundledFFmpegDir points core.ConfigDir at an empty temp dir for the
// duration of a test and returns that dir, so a box that had run
// `roboticus upgrade` does not carry its real ~/.roboticus/ffmpeg into these
// unit tests. It mirrors the sibling camera and audiocapture package helpers.
func isolateBundledFFmpegDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	core.SetConfigFilePathOverride(filepath.Join(dir, "roboticus.toml"))
	t.Cleanup(func() { core.SetConfigFilePathOverride("") })
	return dir
}

// writeBundledFFmpeg installs the given POSIX shell script at the bundled ffmpeg
// location under runtimeDir, standing in for the binary the release ships.
func writeBundledFFmpeg(t *testing.T, runtimeDir, script string) {
	t.Helper()
	bundled := mediadevices.BundledFFmpegPath(runtimeDir)
	if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
		t.Fatalf("create bundled ffmpeg dir: %v", err)
	}
	if err := os.WriteFile(bundled, []byte(script), 0o755); err != nil {
		t.Fatalf("write bundled ffmpeg executable: %v", err)
	}
}
