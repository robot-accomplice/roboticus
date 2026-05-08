package channel

import (
	"context"

	"roboticus/internal/voice"
)

type AudioFormat = voice.AudioFormat

const (
	AudioWav  = voice.AudioWav
	AudioOpus = voice.AudioOpus
	AudioMP3  = voice.AudioMP3
	AudioOgg  = voice.AudioOgg
	AudioPCM  = voice.AudioPCM
)

// VoiceConfig is retained for channel compatibility. Voice business logic is
// implemented by internal/voice; channel code must remain transport-only.
type VoiceConfig struct {
	STTModel         string `mapstructure:"stt_model"`
	TTSModel         string `mapstructure:"tts_model"`
	TTSVoice         string `mapstructure:"tts_voice"`
	LocalSTT         bool   `mapstructure:"local_stt"`
	LocalTTS         bool   `mapstructure:"local_tts"`
	SampleRate       int    `mapstructure:"sample_rate"`
	APIKey           string `mapstructure:"api_key"`
	APIBaseURL       string `mapstructure:"api_base_url"`
	WhisperPath      string `mapstructure:"whisper_path"`
	WhisperModelPath string `mapstructure:"whisper_model_path"`
}

type TranscriptionResult = voice.TranscriptionResult

type VoiceAdapter struct {
	cfg     VoiceConfig
	service *voice.Service
	initErr error
}

func NewVoiceAdapter(cfg VoiceConfig) *VoiceAdapter {
	cfg = defaultVoiceConfig(cfg)
	service, err := voice.NewService(channelVoiceConfig(cfg))
	return &VoiceAdapter{cfg: cfg, service: service, initErr: err}
}

func (v *VoiceAdapter) PlatformName() string { return "voice" }

func (v *VoiceAdapter) Transcribe(ctx context.Context, audio []byte, format AudioFormat) (*TranscriptionResult, error) {
	if v.initErr != nil {
		return nil, v.initErr
	}
	return v.service.Transcribe(ctx, voice.TranscriptionRequest{
		Audio:         audio,
		Format:        format,
		SourceChannel: "voice",
		ContentType:   "audio/" + string(format),
	})
}

func (v *VoiceAdapter) Synthesize(ctx context.Context, text string) ([]byte, error) {
	if v.initErr != nil {
		return nil, v.initErr
	}
	result, err := v.service.Synthesize(ctx, voice.SynthesisRequest{
		Text:          text,
		Format:        AudioMP3,
		SourceChannel: "voice",
	})
	if err != nil {
		return nil, err
	}
	return result.Audio, nil
}

func (v *VoiceAdapter) Stats() (transcriptions, syntheses int64) {
	if v.service == nil {
		return 0, 0
	}
	return v.service.Stats()
}

func defaultVoiceConfig(cfg VoiceConfig) VoiceConfig {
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

func channelVoiceConfig(cfg VoiceConfig) voice.Config {
	sttBackend := voice.BackendOpenAI
	if cfg.LocalSTT {
		sttBackend = voice.BackendWhisperCPP
	}
	ttsBackend := voice.BackendOpenAI
	return voice.Config{
		Enabled:          true,
		STTBackend:       sttBackend,
		TTSBackend:       ttsBackend,
		STTModel:         cfg.STTModel,
		TTSModel:         cfg.TTSModel,
		TTSVoice:         cfg.TTSVoice,
		WhisperPath:      cfg.WhisperPath,
		WhisperModelPath: cfg.WhisperModelPath,
		SampleRate:       cfg.SampleRate,
		APIKey:           cfg.APIKey,
		APIBaseURL:       cfg.APIBaseURL,
	}
}
