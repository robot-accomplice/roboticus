package voice

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
)

type Service struct {
	cfg             Config
	transcriber     Transcriber
	synthesizer     Synthesizer
	transcribeCount atomic.Int64
	synthesizeCount atomic.Int64
}

func NewService(cfg Config) (*Service, error) {
	cfg = DefaultConfig(cfg)
	svc := &Service{cfg: cfg}
	if err := svc.configureTranscriber(cfg); err != nil {
		return nil, err
	}
	if err := svc.configureSynthesizer(cfg); err != nil {
		return nil, err
	}
	return svc, nil
}

// NewTranscriptionService initializes only the runtime STT side. Channel media
// ingress must not be blocked by unrelated TTS installation state.
func NewTranscriptionService(cfg Config) (*Service, error) {
	cfg = DefaultConfig(cfg)
	svc := &Service{cfg: cfg}
	if err := svc.configureTranscriber(cfg); err != nil {
		return nil, err
	}
	return svc, nil
}

// NewSynthesisService initializes only the runtime TTS side. Channel media
// egress must not be blocked by unrelated STT installation state.
func NewSynthesisService(cfg Config) (*Service, error) {
	cfg = DefaultConfig(cfg)
	svc := &Service{cfg: cfg}
	if err := svc.configureSynthesizer(cfg); err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *Service) configureTranscriber(cfg Config) error {
	// The bundled whisper sidecar, when enabled, IS the transcriber - that is what the
	// flag says it does, and it is off by default, so an operator who turns it on has
	// chosen local sidecar transcription over whatever stt_backend named. It replaces
	// the exec-per-call whisper.cpp path entirely: same engine, a daemon-owned process
	// instead of a subprocess per clip, and no operator-installed binary or model.
	if cfg.WhisperSidecarEnable {
		// Both pinned values are what the transcriber checks the endpoint against: the
		// model name is the label a transcript carries, the SHA256 is the artifact
		// comparison that decides whether audio is sent at all. Either one empty would
		// leave a transcriber that cannot detect what it exists to catch, so refuse
		// instead of building it. Config validation rejects these combinations too.
		if strings.TrimSpace(cfg.WhisperSidecarSpec.ModelName) == "" {
			return classify(FailureUnsupported, fmt.Errorf("whisper sidecar is enabled but voice.whisper_sidecar_model_name is unset"))
		}
		if strings.TrimSpace(cfg.WhisperSidecarSpec.SHA256) == "" {
			return classify(FailureUnsupported, fmt.Errorf("whisper sidecar is enabled but voice.whisper_sidecar_sha256 is unset; the endpoint's artifact could not be verified"))
		}
		if strings.TrimSpace(cfg.WhisperSidecarBaseURL) == "" {
			return classify(FailureUnavailable, fmt.Errorf("whisper sidecar is enabled but its endpoint address is unset"))
		}
		s.transcriber = NewWhisperServerTranscriber(WhisperServerConfig{
			BaseURL:        cfg.WhisperSidecarBaseURL,
			ModelName:      cfg.WhisperSidecarSpec.ModelName,
			ArtifactSHA256: cfg.WhisperSidecarSpec.SHA256,
			// The sidecar transcodes channel audio exactly as the exec-per-call path does,
			// so it needs the same operator-configured ffmpeg (see normalizeWhisperAudio).
			FFmpegPath: cfg.FFmpegPath,
		})
		return nil
	}
	switch cfg.STTBackend {
	case BackendWhisperCPP:
		transcriber, err := NewWhisperCPPTranscriber(WhisperCPPConfig{
			ExecutablePath: cfg.WhisperPath,
			ModelPath:      cfg.WhisperModelPath,
			FFmpegPath:     cfg.FFmpegPath,
		})
		if err != nil {
			return err
		}
		s.transcriber = transcriber
	case BackendMacOSSpeech:
		// The macOS on-device Speech helper: local STT that names Apple's recognizer and
		// refuses Apple's cloud. It shares the operator's ffmpeg to normalize channel
		// voice notes before the helper reads the file, exactly as the whisper paths do.
		// The helper is resolved on PATH here; the bundled-runtime install path is wired
		// with the CI packaging work, not this backend.
		transcriber, err := NewMacOSSpeechTranscriber(MacOSSpeechConfig{
			FFmpegPath: cfg.FFmpegPath,
			Locale:     cfg.STTLocale,
		})
		if err != nil {
			return err
		}
		s.transcriber = transcriber
	case BackendOpenAI:
		s.transcriber = NewOpenAIAdapter(cfg)
	default:
		return classify(FailureUnsupported, fmt.Errorf("unsupported STT backend %q", cfg.STTBackend))
	}
	return nil
}

func (s *Service) configureSynthesizer(cfg Config) error {
	switch cfg.TTSBackend {
	case BackendOpenAI:
		s.synthesizer = NewOpenAIAdapter(cfg)
	case BackendPiper:
		synthesizer, err := NewPiperSynthesizer(PiperConfig{
			ExecutablePath: cfg.TTSPath,
			ModelPath:      cfg.TTSModel,
			VoiceID:        cfg.TTSVoice,
			RuntimeDir:     cfg.RuntimeDir,
		})
		if err != nil {
			return err
		}
		s.synthesizer = synthesizer
	case BackendMacOSSay:
		synthesizer, err := NewMacOSSaySynthesizer(MacOSSayConfig{})
		if err != nil {
			return err
		}
		s.synthesizer = synthesizer
	case BackendWhisperCPP:
		// whisper.cpp is STT-only.
		s.synthesizer = unavailableSynthesizer{backend: cfg.TTSBackend}
	default:
		s.synthesizer = unavailableSynthesizer{backend: cfg.TTSBackend}
	}
	return nil
}

func NewServiceWithBackends(cfg Config, transcriber Transcriber, synthesizer Synthesizer) *Service {
	cfg = DefaultConfig(cfg)
	return &Service{cfg: cfg, transcriber: transcriber, synthesizer: synthesizer}
}

func (s *Service) Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("voice service is nil"))
	}
	if !s.cfg.Enabled {
		return nil, classify(FailureDisabled, fmt.Errorf("voice input is disabled"))
	}
	if len(req.Audio) == 0 && req.StorageRef == "" {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("audio input is empty"))
	}
	if s.transcriber == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("no transcriber configured"))
	}
	result, err := s.transcriber.Transcribe(ctx, req)
	if err != nil {
		return nil, err
	}
	minConfidence := s.cfg.MinConfidence
	if minConfidence > 0 && result.Confidence > 0 && result.Confidence < minConfidence {
		return nil, classify(FailureLowConfidence, fmt.Errorf("transcription confidence %.2f below %.2f", result.Confidence, minConfidence))
	}
	s.transcribeCount.Add(1)
	return result, nil
}

func (s *Service) Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("voice service is nil"))
	}
	if !s.cfg.Enabled {
		return nil, classify(FailureDisabled, fmt.Errorf("voice output is disabled"))
	}
	if req.Text == "" {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("synthesis text is empty"))
	}
	if s.synthesizer == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("no synthesizer configured"))
	}
	result, err := s.synthesizer.Synthesize(ctx, req)
	if err != nil {
		return nil, err
	}
	s.synthesizeCount.Add(1)
	return result, nil
}

func (s *Service) Stats() (transcriptions, syntheses int64) {
	if s == nil {
		return 0, 0
	}
	return s.transcribeCount.Load(), s.synthesizeCount.Load()
}

type unavailableSynthesizer struct {
	backend string
}

func (u unavailableSynthesizer) Synthesize(context.Context, SynthesisRequest) (*SynthesisResult, error) {
	return nil, classify(FailureUnsupported, fmt.Errorf("TTS backend %q is not available", u.backend))
}
