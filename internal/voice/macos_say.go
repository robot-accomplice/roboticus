package voice

import (
	"bytes"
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
	macOSSayBinary             = "say"
	macOSSayOutputFilename     = "speech.aiff"
	macOSSayHeaderOnlyMaxBytes = 4096
)

type MacOSSayConfig struct {
	ExecutablePath string
}

type MacOSSaySynthesizer struct {
	executablePath string
}

func NewMacOSSaySynthesizer(cfg MacOSSayConfig) (*MacOSSaySynthesizer, error) {
	exe, err := ResolveMacOSSayExecutable(cfg.ExecutablePath)
	if err != nil {
		return nil, err
	}
	return &MacOSSaySynthesizer{executablePath: exe}, nil
}

func ResolveMacOSSayExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", classify(FailureUnavailable, fmt.Errorf("configured macOS say executable %q unavailable: %w", configured, err))
		}
		return configured, nil
	}
	path, err := exec.LookPath(macOSSayBinary)
	if err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("macOS say executable not found on PATH"))
	}
	return path, nil
}

func (s *MacOSSaySynthesizer) Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("macOS say synthesizer is nil"))
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("synthesis text is empty"))
	}
	start := time.Now()
	dir, err := core.NewCaptureTempDir("say")
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("create say temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	outputPath := filepath.Join(dir, macOSSayOutputFilename)
	args := []string{"-o", outputPath}
	if strings.TrimSpace(req.Voice) != "" {
		args = append(args, "-v", strings.TrimSpace(req.Voice))
	}
	args = append(args, text)
	output, err := exec.CommandContext(ctx, s.executablePath, args...).CombinedOutput()
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("macOS say failed: %w: %s", err, strings.TrimSpace(string(output))))
	}
	audio, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("read say output: %w", err))
	}
	if len(audio) == 0 {
		return nil, classify(FailureBackendFailed, fmt.Errorf("macOS say produced empty audio"))
	}
	if bytes.HasPrefix(audio, []byte("FORM")) && len(audio) <= macOSSayHeaderOnlyMaxBytes {
		return nil, classify(FailureBackendFailed, fmt.Errorf("macOS say produced header-only AIFF (%d bytes); SpeechSynthesis audio service may be unavailable", len(audio)))
	}
	return &SynthesisResult{
		Audio:         audio,
		Backend:       BackendMacOSSay,
		Model:         s.executablePath,
		Voice:         req.Voice,
		Latency:       time.Since(start),
		Format:        AudioAIFF,
		SourceChannel: req.SourceChannel,
	}, nil
}
