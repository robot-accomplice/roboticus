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

	"roboticus/internal/core"
)

const (
	imageSnapBinary         = "imagesnap"
	imageSnapCaptureName    = "frame.jpg"
	imageSnapQuietFlag      = "-q"
	imageSnapWarmupFlag     = "-w"
	imageSnapDeviceFlag     = "-d"
	imageSnapDefaultWarmup  = "0.5"
	imageSnapPermissionText = "camera access not granted"
)

type ImageSnapConfig struct {
	ExecutablePath string
}

type ImageSnapProvider struct {
	executablePath string
}

func NewImageSnapProvider(cfg ImageSnapConfig) (*ImageSnapProvider, error) {
	exe, err := ResolveImageSnapExecutable(cfg.ExecutablePath)
	if err != nil {
		return nil, err
	}
	return &ImageSnapProvider{executablePath: exe}, nil
}

func ResolveImageSnapExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", classify(FailureUnavailable, fmt.Errorf("configured imagesnap executable %q unavailable: %w", configured, err))
		}
		return configured, nil
	}
	path, err := exec.LookPath(imageSnapBinary)
	if err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("imagesnap executable not found on PATH"))
	}
	return path, nil
}

func (p *ImageSnapProvider) Capture(ctx context.Context, req CaptureRequest) (*Frame, error) {
	if p == nil {
		return nil, fmt.Errorf("imagesnap provider is nil")
	}
	start := time.Now()
	dir, err := core.NewCaptureTempDir("imagesnap")
	if err != nil {
		return nil, fmt.Errorf("create imagesnap temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	outputPath := filepath.Join(dir, imageSnapCaptureName)
	args := []string{imageSnapQuietFlag, imageSnapWarmupFlag, imageSnapDefaultWarmup}
	if device := strings.TrimSpace(req.DeviceID); device != "" {
		args = append(args, imageSnapDeviceFlag, device)
	}
	args = append(args, outputPath)

	output, err := exec.CommandContext(ctx, p.executablePath, args...).CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(output))
		if ctx.Err() != nil {
			return nil, fmt.Errorf("imagesnap capture timed out or was cancelled; check camera permission and device availability: %w", ctx.Err())
		}
		if strings.Contains(strings.ToLower(text), imageSnapPermissionText) {
			return nil, fmt.Errorf("imagesnap camera permission denied; macOS grants Camera permission to the launching application, so grant Camera access to the terminal, IDE, or agent app that started Roboticus and verify with %q -d %q <output.jpg>", p.executablePath, firstNonEmpty(req.DeviceID, "default"))
		}
		return nil, fmt.Errorf("imagesnap capture failed: %w: %s", err, text)
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, fmt.Errorf("read imagesnap frame: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("imagesnap produced empty frame")
	}
	width, height := decodeImageDimensions(data)
	return &Frame{
		Data:        data,
		ContentType: DefaultFrameMime,
		Width:       width,
		Height:      height,
		CapturedAt:  start.UTC(),
		Source:      firstNonEmpty(req.Source, "camera"),
		Provider:    ProviderImageSnap,
		DeviceID:    firstNonEmpty(req.DeviceID, "default"),
	}, nil
}

func decodeImageDimensions(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}
