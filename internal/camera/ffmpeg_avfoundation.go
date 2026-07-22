package camera

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	_ "image/jpeg"

	"roboticus/internal/llm"

	"roboticus/internal/core"
)

const (
	ffmpegBinary              = "ffmpeg"
	ffmpegDefaultAVFDevice    = "0:none"
	ffmpegDefaultFrameRate    = "30"
	ffmpegDefaultPixelFormat  = "nv12"
	ffmpegCaptureOutputName   = "frame.jpg"
	ffmpegAVFoundationFormat  = "avfoundation"
	ffmpegCaptureQualityValue = "2"
)

type FFmpegAVFoundationConfig struct {
	ExecutablePath string
}

type FFmpegAVFoundationProvider struct {
	executablePath string
}

func NewFFmpegAVFoundationProvider(cfg FFmpegAVFoundationConfig) (*FFmpegAVFoundationProvider, error) {
	exe, err := ResolveFFmpegExecutable(cfg.ExecutablePath)
	if err != nil {
		return nil, err
	}
	return &FFmpegAVFoundationProvider{executablePath: exe}, nil
}

func ResolveFFmpegExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", classify(FailureUnavailable, fmt.Errorf("configured ffmpeg executable %q unavailable: %w", configured, err))
		}
		return configured, nil
	}
	path, err := exec.LookPath(ffmpegBinary)
	if err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("ffmpeg executable not found on PATH"))
	}
	return path, nil
}

func (p *FFmpegAVFoundationProvider) Capture(ctx context.Context, req CaptureRequest) (*Frame, error) {
	if p == nil {
		return nil, fmt.Errorf("ffmpeg AVFoundation provider is nil")
	}
	device := strings.TrimSpace(req.DeviceID)
	if device == "" {
		device = ffmpegDefaultAVFDevice
	}
	start := time.Now()
	dir, err := core.NewCaptureTempDir("camera")
	if err != nil {
		return nil, fmt.Errorf("create camera temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	outputPath := filepath.Join(dir, ffmpegCaptureOutputName)
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-f", ffmpegAVFoundationFormat,
		"-framerate", ffmpegDefaultFrameRate,
		"-pixel_format", ffmpegDefaultPixelFormat,
		"-i", device,
		"-frames:v", "1",
		"-q:v", ffmpegCaptureQualityValue,
		"-y", outputPath,
	}
	output, err := exec.CommandContext(ctx, p.executablePath, args...).CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ffmpeg capture timed out or was cancelled; check camera permission, device availability, and whether another process owns the camera: %w", ctx.Err())
		}
		return nil, fmt.Errorf("ffmpeg capture failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, fmt.Errorf("read captured frame: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("ffmpeg capture produced empty frame")
	}
	width, height := decodeJPEGDimensions(data)
	return &Frame{
		Data:        data,
		ContentType: DefaultFrameMime,
		Width:       width,
		Height:      height,
		CapturedAt:  start.UTC(),
		Source:      firstNonEmpty(req.Source, llm.SourceCamera),
		Provider:    ProviderFFmpegAVF,
		DeviceID:    device,
	}, nil
}

func decodeJPEGDimensions(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}
