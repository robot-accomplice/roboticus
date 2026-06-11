package video

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const defaultFFmpegBinary = "ffmpeg"

type FFmpegExtractor struct {
	executable string
}

func NewFFmpegExtractor(executable string) *FFmpegExtractor {
	if strings.TrimSpace(executable) == "" {
		executable = defaultFFmpegBinary
	}
	return &FFmpegExtractor{executable: executable}
}

func (e *FFmpegExtractor) ExtractFrames(ctx context.Context, req ExtractRequest) ([]Frame, error) {
	if e == nil {
		return nil, fmt.Errorf("ffmpeg extractor is nil")
	}
	if strings.TrimSpace(req.VideoPath) == "" {
		return nil, fmt.Errorf("video path is required")
	}
	if strings.TrimSpace(req.WorkDir) == "" {
		return nil, fmt.Errorf("work directory is required")
	}
	if req.MaxFrames <= 0 {
		return nil, fmt.Errorf("max frames must be positive")
	}
	if err := os.MkdirAll(req.WorkDir, 0o700); err != nil {
		return nil, fmt.Errorf("prepare frame directory: %w", err)
	}

	pattern := filepath.Join(req.WorkDir, "frame-%03d.jpg")
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-i", req.VideoPath,
		"-frames:v", fmt.Sprintf("%d", req.MaxFrames),
		"-q:v", "3",
		pattern,
	}
	cmd := exec.CommandContext(ctx, e.executable, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("ffmpeg extract frames: %s", msg)
	}

	matches, err := filepath.Glob(filepath.Join(req.WorkDir, "frame-*.jpg"))
	if err != nil {
		return nil, fmt.Errorf("list extracted frames: %w", err)
	}
	sort.Strings(matches)
	if len(matches) > req.MaxFrames {
		matches = matches[:req.MaxFrames]
	}
	frames := make([]Frame, 0, len(matches))
	for i, path := range matches {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read extracted frame %s: %w", path, err)
		}
		if len(data) == 0 {
			continue
		}
		frames = append(frames, Frame{
			Name:      fmt.Sprintf("video frame %d", i+1),
			MediaType: DefaultFrameMime,
			Data:      data,
			Index:     i + 1,
		})
	}
	return frames, nil
}
