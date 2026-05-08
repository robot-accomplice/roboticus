package channel

import (
	"context"
	"errors"

	"roboticus/internal/llm"
	"roboticus/internal/voice"
)

const voicePlatformName = llm.SourceVoice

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

var ErrVoiceAdapterTransportOnly = errors.New("voice channel adapter is transport-only; use the runtime voice service")

type VoiceAdapter struct {
	cfg VoiceConfig
}

func NewVoiceAdapter(cfg VoiceConfig) *VoiceAdapter {
	cfg = defaultVoiceConfig(cfg)
	return &VoiceAdapter{cfg: cfg}
}

func (v *VoiceAdapter) PlatformName() string { return voicePlatformName }

func (v *VoiceAdapter) Transcribe(ctx context.Context, audio []byte, format AudioFormat) (*TranscriptionResult, error) {
	_, _, _ = ctx, audio, format
	return nil, ErrVoiceAdapterTransportOnly
}

func (v *VoiceAdapter) Synthesize(ctx context.Context, text string) ([]byte, error) {
	_, _ = ctx, text
	return nil, ErrVoiceAdapterTransportOnly
}

func (v *VoiceAdapter) Stats() (transcriptions, syntheses int64) {
	return 0, 0
}

func defaultVoiceConfig(cfg VoiceConfig) VoiceConfig {
	if cfg.STTModel == "" {
		cfg.STTModel = voice.DefaultSTTModel
	}
	if cfg.TTSModel == "" {
		cfg.TTSModel = voice.DefaultTTSModel
	}
	if cfg.TTSVoice == "" {
		cfg.TTSVoice = voice.DefaultTTSVoice
	}
	if cfg.SampleRate == 0 {
		cfg.SampleRate = voice.DefaultSampleRate
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = voice.DefaultAPIBaseURL
	}
	return cfg
}
