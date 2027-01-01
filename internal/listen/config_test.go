package listen

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/voice"
)

func TestConfigFromCore_CarriesTurnkeyDefaults(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Listen.Enabled = true
	lc := ConfigFromCore(cfg)

	if lc.WakePhrase == "" {
		t.Fatal("resolved listen config must carry the shipped wake phrase")
	}
	if lc.VAD.EnergyFloor <= 0 || lc.VAD.MinZeroCrossings <= 0 || lc.VAD.HangoverFrames <= 0 {
		t.Fatalf("resolved VAD config must be coherent: %+v", lc.VAD)
	}
	if lc.StreamOptions.SampleRateHz <= 0 || lc.StreamOptions.Channels <= 0 {
		t.Fatalf("resolved stream options must be coherent: %+v", lc.StreamOptions)
	}
	if lc.RetryBackoff <= 0 {
		t.Fatalf("resolved retry backoff must be positive: %v", lc.RetryBackoff)
	}
}

// Enabling the listen loop is itself the intent to transcribe captured audio, so
// the listen STT path is enabled without a separate [voice].enabled flag, and it
// carries whatever STT backend the operator configured. When the operator has
// turned on the whisper sidecar, the listen loop transcribes through it: that is
// the turnkey sidecar transcriber.
func TestVoiceConfigForListen_EnablesSTTAndHonorsSidecar(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Listen.Enabled = true
	// Voice channel path left OFF: the listen path must not depend on it.
	cfg.Voice.Enabled = false
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "abc123"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "deadbeef"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"

	vc := VoiceConfigForListen(cfg)
	if !vc.Enabled {
		t.Fatal("the listen STT path must be enabled even when the voice channel is off")
	}
	if !vc.WhisperSidecarEnable {
		t.Fatal("the listen transcriber must honor the operator's whisper sidecar selection")
	}
}

// The turnkey [listen] enabled = true path must NOT default to streaming raw ambient
// microphone audio to a cloud STT endpoint. An always-on ambient microphone defaults
// to a local on-device engine so captured audio never leaves the machine without an
// explicit opt-in. The global [voice] STT default is cloud ("openai"); the listen path
// must decouple from it and resolve to a local engine by default.
func TestVoiceConfigForListen_DefaultsToLocalNotCloud(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Listen.Enabled = true
	// Sanity: the global voice default this path must NOT inherit is cloud.
	if voice.NormalizeBackend(cfg.Voice.STTBackend) != voice.BackendOpenAI {
		t.Fatalf("precondition: the [voice] STT default is expected to be cloud, got %q", cfg.Voice.STTBackend)
	}

	vc := VoiceConfigForListen(cfg)
	if voice.NormalizeBackend(vc.STTBackend) == voice.BackendOpenAI {
		t.Fatalf("the turnkey listen loop must default to a LOCAL STT engine, not the cloud endpoint: got %q", vc.STTBackend)
	}
}

// An operator who deliberately wants cloud STT for the always-on loop opts in through
// [listen] stt_backend; that explicit choice must be honored rather than overridden by
// the local-first default.
func TestVoiceConfigForListen_HonorsExplicitCloudOptIn(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Listen.Enabled = true
	cfg.Listen.STTBackend = voice.BackendOpenAI

	vc := VoiceConfigForListen(cfg)
	if voice.NormalizeBackend(vc.STTBackend) != voice.BackendOpenAI {
		t.Fatalf("an explicit [listen] stt_backend = openai must be honored: got %q", vc.STTBackend)
	}
}
