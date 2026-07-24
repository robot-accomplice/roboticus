package listen

import (
	"roboticus/internal/audiocapture"
	"roboticus/internal/core"
	"roboticus/internal/voice"
)

// ConfigFromCore resolves a core.Config into the listen Session Config, applying
// the turnkey defaults through the core Effective accessors so an operator who
// set only [listen] enabled = true gets a coherent loop.
func ConfigFromCore(cfg core.Config) Config {
	lc := cfg.Listen
	return Config{
		StreamOptions: audiocapture.StreamOptions{
			DeviceID:     lc.DeviceID,
			SampleRateHz: lc.EffectiveSampleRate(),
			Channels:     lc.EffectiveChannels(),
		},
		VAD: VADConfig{
			EnergyFloor:      lc.EffectiveEnergyFloor(),
			MinZeroCrossings: lc.EffectiveMinZeroCrossings(),
			HangoverFrames:   lc.EffectiveHangoverFrames(),
		},
		WakePhrase:   lc.EffectiveWakePhrase(),
		Platform:     ListenPlatform,
		RetryBackoff: lc.EffectiveRetryBackoff(),
	}
}

// VoiceConfigForListen builds the voice.Config the listen loop transcribes
// through. Enabling the listen loop is itself the intent to transcribe captured
// audio, so the STT path is forced on without a separate [voice].enabled flag;
// STT backend selection remains the operator's, so when they enabled the whisper
// sidecar the listen loop transcribes through it (the turnkey sidecar
// transcriber). The listen path never flips the sidecar on by itself: an absent
// or partial pin stays the operator's choice, not a silent auto-enable.
func VoiceConfigForListen(cfg core.Config) voice.Config {
	vc := voice.ConfigFromCore(cfg)
	vc.Enabled = true
	return vc
}
