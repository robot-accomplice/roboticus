package core

import (
	"strings"
	"testing"
)

// A whisper sidecar enabled with a fully pinned spec is coherent and must pass. This is
// the positive-path companion to the rejection cases below: the coherence rule must not
// misfire on a valid, fully-configured sidecar.
func TestConfig_Validate_WhisperSidecarEnabledConfiguredPasses(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "deadbeef"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("enabled + fully-configured whisper sidecar must pass, got: %v", err)
	}
}

// The whisper-sidecar analogue of the v1.6.0 bundled-chat littlelamb footgun (#268 part
// 2): enabling the sidecar without a usable pinned spec must fail validation fast+loud at
// config time, not surface later as a runtime timeout when the sidecar can't provision.
func TestConfig_Validate_WhisperSidecarEnabledMissingSHA256Rejected(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	// WhisperSidecarSHA256 left empty.
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected coherence error: whisper sidecar enabled with no sha256 pin")
	}
	if !strings.Contains(err.Error(), "sha256") {
		t.Errorf("error must name the missing sha256 field; got: %v", err)
	}
}

// A missing ModelName is rejected too: it is required beyond the download pin because it
// is what every transcript names for forensics (mirrors voice.WhisperSpec.IsConfigured).
func TestConfig_Validate_WhisperSidecarEnabledMissingModelNameRejected(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "deadbeef"
	// WhisperSidecarModelName left empty.
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected coherence error: whisper sidecar enabled with no model name")
	}
	if !strings.Contains(err.Error(), "model_name") {
		t.Errorf("error must name the missing model name field; got: %v", err)
	}
}

// Disabled is not an error: an unconfigured spec with the sidecar off is the ordinary "no
// whisper sidecar configured" state, not a footgun.
func TestConfig_Validate_WhisperSidecarDisabledUnconfiguredPasses(t *testing.T) {
	cfg := DefaultConfig() // WhisperSidecarEnable defaults false; all pin fields empty.
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled + unconfigured whisper sidecar must pass, got: %v", err)
	}
}
