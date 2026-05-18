package voice

import (
	"context"
	"fmt"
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
	switch cfg.STTBackend {
	case BackendWhisperCPP:
		transcriber, err := NewWhisperCPPTranscriber(WhisperCPPConfig{
			ExecutablePath: cfg.WhisperPath,
			ModelPath:      cfg.WhisperModelPath,
			FFmpegPath:     cfg.FFmpegPath,
		})
		if err != nil {
			return nil, err
		}
		svc.transcriber = transcriber
	case BackendOpenAI:
		svc.transcriber = NewOpenAIAdapter(cfg)
	default:
		return nil, classify(FailureUnsupported, fmt.Errorf("unsupported STT backend %q", cfg.STTBackend))
	}
	switch cfg.TTSBackend {
	case BackendOpenAI:
		svc.synthesizer = NewOpenAIAdapter(cfg)
	case BackendPiper:
		synthesizer, err := NewPiperSynthesizer(PiperConfig{
			ExecutablePath: cfg.TTSPath,
			ModelPath:      cfg.TTSModel,
			RuntimeDir:     cfg.RuntimeDir,
		})
		if err != nil {
			return nil, err
		}
		svc.synthesizer = synthesizer
	case BackendMacOSSay:
		synthesizer, err := NewMacOSSaySynthesizer(MacOSSayConfig{})
		if err != nil {
			return nil, err
		}
		svc.synthesizer = synthesizer
	case BackendWhisperCPP:
		// whisper.cpp is STT-only.
		svc.synthesizer = unavailableSynthesizer{backend: cfg.TTSBackend}
	default:
		svc.synthesizer = unavailableSynthesizer{backend: cfg.TTSBackend}
	}
	return svc, nil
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
