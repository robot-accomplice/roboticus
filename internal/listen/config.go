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
			// The buffer holds interleaved samples across channels, so the sample cap
			// is the duration ceiling times the per-second sample count (rate x channels).
			MaxSegmentSamples:           lc.EffectiveMaxSegmentSeconds() * lc.EffectiveSampleRate() * lc.EffectiveChannels(),
			AdaptiveTurnEnd:             lc.AdaptiveTurnEnd,
			MidClauseHangoverMultiplier: lc.MidClauseHangoverMultiplier,
		},
		WakePhrase:    lc.EffectiveWakePhrase(),
		WakeAliases:   lc.WakeAliases,
		AlwaysRespond: lc.AlwaysRespond,
		Platform:      ListenPlatform,
		RetryBackoff:  lc.EffectiveRetryBackoff(),
		HandleTimeout: lc.EffectiveHandleTimeout(),
	}
}

// VoiceConfigForListen builds the voice.Config the listen loop transcribes
// through. Enabling the listen loop is itself the intent to transcribe captured
// audio, so the STT path is forced on without a separate [voice].enabled flag.
//
// The STT backend is taken from the [listen] section, NOT the [voice] section:
// an always-on ambient microphone defaults to a LOCAL on-device engine
// (EffectiveSTTBackend resolves an unset value to "local") so captured ambient
// audio never leaves the machine without an explicit opt-in. This decouples the
// always-on loop from the cloud [voice] STT default, which would otherwise stream
// raw ambient audio to a cloud endpoint by default. An operator who deliberately
// wants cloud STT for the listen loop sets [listen] stt_backend = "openai".
//
// The whisper sidecar is honored independently: when the operator enabled it,
// configureTranscriber uses it regardless of the named backend. The listen path
// never flips the sidecar on by itself: an absent or partial pin stays the
// operator's choice, not a silent auto-enable.
func VoiceConfigForListen(cfg core.Config) voice.Config {
	vc := voice.ConfigFromCore(cfg)
	vc.Enabled = true
	vc.STTBackend = cfg.Listen.EffectiveSTTBackend()
	return vc
}
