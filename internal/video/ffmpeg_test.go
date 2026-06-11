package video

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFFmpegExtractor_UsesExecutableAndReadsFrames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake is unix-only")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "ffmpeg")
	script := `#!/usr/bin/env bash
out="${@: -1}"
printf 'jpeg-one' > "${out/\%03d/001}"
printf 'jpeg-two' > "${out/\%03d/002}"
`
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	extractor := NewFFmpegExtractor(fake)
	frames, err := extractor.ExtractFrames(context.Background(), ExtractRequest{
		VideoPath: videoPath,
		MaxFrames: 2,
		WorkDir:   filepath.Join(dir, "frames"),
	})
	if err != nil {
		t.Fatalf("ExtractFrames: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("frames = %d, want 2", len(frames))
	}
	if string(frames[0].Data) != "jpeg-one" {
		t.Fatalf("frame data = %q", frames[0].Data)
	}
}
