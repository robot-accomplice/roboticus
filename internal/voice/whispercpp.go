package voice

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/core"
)

const (
	whisperInputPrefix      = "input"
	whisperTranscriptPrefix = "transcript"
)

type WhisperCPPConfig struct {
	ExecutablePath string
	ModelPath      string
	FFmpegPath     string
}

type WhisperCPPTranscriber struct {
	executablePath string
	modelPath      string
	ffmpegPath     string
}

func NewWhisperCPPTranscriber(cfg WhisperCPPConfig) (*WhisperCPPTranscriber, error) {
	exe, err := ResolveWhisperCPPExecutable(cfg.ExecutablePath)
	if err != nil {
		return nil, err
	}
	model, err := resolveWhisperModel(cfg.ModelPath)
	if err != nil {
		return nil, err
	}
	ffmpegPath := strings.TrimSpace(cfg.FFmpegPath)
	return &WhisperCPPTranscriber{executablePath: exe, modelPath: model, ffmpegPath: ffmpegPath}, nil
}

// resolveWhisperModel checks the model artifact, which is separate from the executable: whisper.cpp
// installed with no model is present and unusable. Shared with the readiness check so an answer
// about whether the backend can run agrees with what actually happens when it starts.
func resolveWhisperModel(configured string) (string, error) {
	model := strings.TrimSpace(configured)
	if model == "" {
		return "", classify(FailureUnavailable, fmt.Errorf("whisper.cpp model path is required"))
	}
	if _, err := os.Stat(model); err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("whisper.cpp model path %q unavailable: %w", model, err))
	}
	return model, nil
}

func ResolveWhisperCPPExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", classify(FailureUnavailable, fmt.Errorf("configured whisper.cpp executable %q unavailable: %w", configured, err))
		}
		return runnableHere(configured, "whisper.cpp executable")
	}
	for _, name := range []string{"whisper-cli", "whisper"} {
		if path, err := exec.LookPath(name); err == nil {
			return runnableHere(path, "whisper.cpp executable")
		}
	}
	return "", classify(FailureUnavailable, fmt.Errorf("whisper.cpp executable not found on PATH"))
}

func (w *WhisperCPPTranscriber) Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error) {
	if w == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("whisper.cpp transcriber is nil"))
	}
	if len(req.Audio) == 0 {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("audio input is empty"))
	}
	start := time.Now()
	dir, err := core.NewCaptureTempDir("whisper")
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("create whisper temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	// Normalization is shared with the bundled sidecar (normalizeWhisperAudio): one rule
	// for what whisper.cpp can be handed, one ffmpeg resolver, one unsupported-format
	// refusal. The file written below is therefore always something whisper.cpp reads.
	audio, format, err := normalizeWhisperAudio(ctx, w.ffmpegPath, req.Audio, req.Format)
	if err != nil {
		return nil, err
	}
	ext := strings.TrimPrefix(string(format), ".")
	if ext == "" {
		ext = string(AudioWav)
	}
	audioPath := filepath.Join(dir, whisperInputPrefix+"."+ext)
	if err := os.WriteFile(audioPath, audio, 0o600); err != nil {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("write whisper audio input: %w", err))
	}
	outPrefix := filepath.Join(dir, whisperTranscriptPrefix)
	cmd := exec.CommandContext(ctx, w.executablePath,
		"-m", w.modelPath,
		"-f", audioPath,
		"-oj",
		"-of", outPrefix,
		"-np",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("whisper.cpp failed: %w: %s", err, strings.TrimSpace(string(output))))
	}
	raw, err := os.ReadFile(outPrefix + ".json")
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("read whisper.cpp json output %q: %w; command output: %s", outPrefix+".json", err, strings.TrimSpace(string(output))))
	}
	text, language, duration, confidence, err := parseWhisperCPPJSON(raw)
	if err != nil {
		return nil, classify(FailureBackendFailed, err)
	}
	return &TranscriptionResult{
		Text:          text,
		Language:      language,
		Duration:      duration,
		Confidence:    confidence,
		Backend:       BackendWhisperCPP,
		Model:         w.modelPath,
		Latency:       time.Since(start),
		Format:        req.Format,
		SourceChannel: req.SourceChannel,
	}, nil
}

func parseWhisperCPPJSON(raw []byte) (text, language string, duration, confidence float64, err error) {
	var payload struct {
		Text   string `json:"text"`
		Result struct {
			Language string `json:"language"`
		} `json:"result"`
		Transcription []struct {
			Text       string  `json:"text"`
			Confidence float64 `json:"confidence"`
			Timestamps struct {
				From string `json:"from"`
				To   string `json:"to"`
			} `json:"timestamps"`
		} `json:"transcription"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", "", 0, 0, fmt.Errorf("decode whisper.cpp json output: %w", err)
	}
	text = strings.TrimSpace(payload.Text)
	if text == "" {
		var parts []string
		var totalConfidence float64
		var confidenceCount int
		for _, seg := range payload.Transcription {
			if strings.TrimSpace(seg.Text) != "" {
				parts = append(parts, strings.TrimSpace(seg.Text))
			}
			if seg.Confidence > 0 {
				totalConfidence += seg.Confidence
				confidenceCount++
			}
		}
		text = strings.Join(parts, " ")
		if confidenceCount > 0 {
			confidence = totalConfidence / float64(confidenceCount)
		}
	}
	if confidence == 0 {
		confidence = 1.0
	}
	language = payload.Result.Language
	if strings.TrimSpace(text) == "" {
		return "", language, duration, confidence, fmt.Errorf("whisper.cpp produced an empty transcript")
	}
	return text, language, duration, confidence, nil
}
