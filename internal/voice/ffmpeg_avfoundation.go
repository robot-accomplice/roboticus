package voice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/core"
)

const (
	ffmpegBinary             = "ffmpeg"
	ffmpegAVFoundationFormat = "avfoundation"
	ffmpegAudioSampleRate    = "16000"
	ffmpegAudioChannels      = "1"
	ffmpegDefaultAudioDevice = "none:0"
	ffmpegRecordingOutput    = "input.wav"
)

type FFmpegAVFoundationRecorderConfig struct {
	ExecutablePath string
}

type FFmpegAVFoundationRecorder struct {
	executablePath string
}

func NewFFmpegAVFoundationRecorder(cfg FFmpegAVFoundationRecorderConfig) (*FFmpegAVFoundationRecorder, error) {
	exe, err := resolveFFmpegExecutable(cfg.ExecutablePath)
	if err != nil {
		return nil, err
	}
	return &FFmpegAVFoundationRecorder{executablePath: exe}, nil
}

func (r *FFmpegAVFoundationRecorder) Record(ctx context.Context, req RecordingRequest) (*RecordingResult, error) {
	if r == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("ffmpeg AVFoundation recorder is nil"))
	}
	device := strings.TrimSpace(req.DeviceID)
	if device == "" {
		device = ffmpegDefaultAudioDevice
	}
	duration := req.Duration
	if duration <= 0 {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("recording duration must be positive"))
	}
	format := req.Format
	if format == "" {
		format = AudioWav
	}
	dir, err := core.NewCaptureTempDir("voice-record")
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("create voice temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	outputName := req.Filename
	if strings.TrimSpace(outputName) == "" {
		outputName = ffmpegRecordingOutput
	}
	outputPath := filepath.Join(dir, filepath.Base(outputName))
	start := time.Now()
	args := buildFFmpegAVFoundationRecordArgs(device, duration, outputPath)
	output, err := exec.CommandContext(ctx, r.executablePath, args...).CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return nil, classify(FailureBackendFailed, fmt.Errorf("ffmpeg audio capture timed out or was cancelled; check microphone permission and whether another process owns the device: %w", ctx.Err()))
		}
		return nil, classify(FailureBackendFailed, fmt.Errorf("ffmpeg audio capture failed: %w: %s", err, strings.TrimSpace(string(output))))
	}
	audio, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("read recorded audio: %w", err))
	}
	if len(audio) == 0 {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("ffmpeg audio capture produced empty audio"))
	}
	return &RecordingResult{
		Audio:    audio,
		DeviceID: device,
		Format:   format,
		Latency:  time.Since(start),
		Filename: outputName,
	}, nil
}

func buildFFmpegAVFoundationRecordArgs(device string, duration time.Duration, outputPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-f", ffmpegAVFoundationFormat,
		"-i", device,
		"-t", fmt.Sprintf("%.3f", duration.Seconds()),
		"-ar", ffmpegAudioSampleRate,
		"-ac", ffmpegAudioChannels,
		"-y", outputPath,
	}
}

func resolveFFmpegExecutable(configured string) (string, error) {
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
