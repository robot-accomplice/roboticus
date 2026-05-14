package voice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	piperBinary         = "piper"
	piperOutputFilename = "speech.wav"
	piperModelFlag      = "--model"
	piperOutputFileFlag = "--output_file"
	piperSpeakerFlag    = "--speaker"
	TTSVoiceNeutral     = "neutral"
)

type PiperConfig struct {
	ExecutablePath string
	ModelPath      string
}

type PiperSynthesizer struct {
	executablePath string
	modelPath      string
}

func NewPiperSynthesizer(cfg PiperConfig) (*PiperSynthesizer, error) {
	exe, err := resolvePiperExecutable(cfg.ExecutablePath)
	if err != nil {
		return nil, err
	}
	modelPath := strings.TrimSpace(cfg.ModelPath)
	if modelPath == "" {
		return nil, classify(FailureUnavailable, fmt.Errorf("piper model path is required"))
	}
	if _, err := os.Stat(modelPath); err != nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("configured piper model %q unavailable: %w", modelPath, err))
	}
	return &PiperSynthesizer{executablePath: exe, modelPath: modelPath}, nil
}

func resolvePiperExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", classify(FailureUnavailable, fmt.Errorf("configured piper executable %q unavailable: %w", configured, err))
		}
		return configured, nil
	}
	path, err := exec.LookPath(piperBinary)
	if err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("piper executable not found on PATH"))
	}
	return path, nil
}

func (s *PiperSynthesizer) Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("piper synthesizer is nil"))
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("synthesis text is empty"))
	}
	start := time.Now()
	dir, err := os.MkdirTemp("", "roboticus-piper-*")
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("create piper temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	outputPath := filepath.Join(dir, piperOutputFilename)
	args := buildPiperSynthesisArgs(s.modelPath, outputPath, req.Voice)
	cmd := exec.CommandContext(ctx, s.executablePath, args...)
	cmd.Stdin = strings.NewReader(text + "\n")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("piper failed: %w: %s", err, strings.TrimSpace(string(output))))
	}
	audio, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("read piper output: %w", err))
	}
	if len(audio) == 0 {
		return nil, classify(FailureBackendFailed, fmt.Errorf("piper produced empty audio"))
	}
	return &SynthesisResult{
		Audio:         audio,
		Backend:       BackendPiper,
		Model:         s.modelPath,
		Voice:         req.Voice,
		Latency:       time.Since(start),
		Format:        AudioWav,
		SourceChannel: req.SourceChannel,
	}, nil
}

func buildPiperSynthesisArgs(modelPath, outputPath, speaker string) []string {
	args := []string{piperModelFlag, modelPath, piperOutputFileFlag, outputPath}
	if trimmed := strings.TrimSpace(speaker); piperSpeakerIDIsValid(trimmed) {
		args = append(args, piperSpeakerFlag, trimmed)
	}
	return args
}

func piperSpeakerIDIsValid(speaker string) bool {
	if speaker == "" {
		return false
	}
	if strings.EqualFold(speaker, TTSVoiceNeutral) {
		return false
	}
	_, err := strconv.Atoi(speaker)
	return err == nil
}
