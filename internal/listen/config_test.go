package listen

import (
	"testing"

	"roboticus/internal/core"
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
