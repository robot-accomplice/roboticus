package voice

import (
	"context"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/llm"
)

type AudioFormat string

const (
	AudioWav  AudioFormat = "wav"
	AudioOpus AudioFormat = "opus"
	AudioMP3  AudioFormat = "mp3"
	AudioOgg  AudioFormat = "ogg"
	AudioPCM  AudioFormat = "pcm"
)

const (
	BackendOpenAI     = "openai"
	BackendWhisperCPP = "whisper.cpp"

	FailureDisabled      = "disabled"
	FailureUnsupported   = "unsupported"
	FailureUnavailable   = "unavailable"
	FailureInvalidAudio  = "invalid_audio"
	FailureLowConfidence = "low_confidence"
	FailureBackendFailed = "backend_failed"
)

type Config struct {
	Enabled bool

	STTBackend string
	TTSBackend string
	STTModel   string
	TTSModel   string
	TTSVoice   string

	WhisperPath      string
	WhisperModelPath string

	SampleRate    int
	MinConfidence float64
	APIKey        string
	APIBaseURL    string
}

type TranscriptionRequest struct {
	Audio         []byte
	Format        AudioFormat
	SourceChannel string
	StorageRef    string
	Filename      string
	ContentType   string
}

type TranscriptionResult struct {
	Text          string        `json:"text"`
	Language      string        `json:"language,omitempty"`
	Duration      float64       `json:"duration,omitempty"`
	Confidence    float64       `json:"confidence"`
	Backend       string        `json:"backend"`
	Model         string        `json:"model,omitempty"`
	Latency       time.Duration `json:"latency,omitempty"`
	Format        AudioFormat   `json:"format,omitempty"`
	SourceChannel string        `json:"source_channel,omitempty"`
}

type SynthesisRequest struct {
	Text          string
	Format        AudioFormat
	Voice         string
	SourceChannel string
}

type SynthesisResult struct {
	Audio         []byte        `json:"-"`
	Backend       string        `json:"backend"`
	Model         string        `json:"model,omitempty"`
	Voice         string        `json:"voice,omitempty"`
	Latency       time.Duration `json:"latency,omitempty"`
	Format        AudioFormat   `json:"format,omitempty"`
	SourceChannel string        `json:"source_channel,omitempty"`
}

type Error struct {
	Class string
	Err   error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return e.Class
	}
	return e.Class + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func classify(class string, err error) error {
	return &Error{Class: class, Err: err}
}

type Transcriber interface {
	Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error)
}

type Synthesizer interface {
	Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error)
}

func NormalizeBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "openai", "cloud":
		return BackendOpenAI
	case "whispercpp", "whisper-cpp", "whisper.cpp", "local", "local_whisper":
		return BackendWhisperCPP
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func DefaultConfig(cfg Config) Config {
	cfg.STTBackend = NormalizeBackend(cfg.STTBackend)
	cfg.TTSBackend = NormalizeBackend(cfg.TTSBackend)
	if cfg.STTModel == "" {
		cfg.STTModel = "whisper-large-v3"
	}
	if cfg.TTSModel == "" {
		cfg.TTSModel = "tts-1"
	}
	if cfg.TTSVoice == "" {
		cfg.TTSVoice = "alloy"
	}
	if cfg.SampleRate == 0 {
		cfg.SampleRate = 16000
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = "https://api.openai.com/v1"
	}
	return cfg
}

func AudioContentPart(req TranscriptionRequest, result *TranscriptionResult) llm.ContentPart {
	name := req.Filename
	if name == "" {
		name = "voice-input." + string(req.Format)
	}
	return llm.ContentPart{
		Type:       llm.ContentPartAudioRef,
		Name:       name,
		MediaType:  firstNonEmpty(req.ContentType, "audio/"+string(req.Format)),
		SizeBytes:  int64(len(req.Audio)),
		Source:     firstNonEmpty(req.SourceChannel, "voice"),
		Provenance: "user_supplied",
		StorageRef: firstNonEmpty(req.StorageRef, "ephemeral://voice/current-turn"),
		Consent:    llm.ConsentGranted,
		Retention:  llm.RetentionEphemeral,
		Text:       transcriptSummary(result),
	}
}

func transcriptSummary(result *TranscriptionResult) string {
	if result == nil || strings.TrimSpace(result.Text) == "" {
		return ""
	}
	return fmt.Sprintf("Audio transcript: %s", strings.TrimSpace(result.Text))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
