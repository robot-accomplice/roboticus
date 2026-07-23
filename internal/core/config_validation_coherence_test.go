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
// is what every transcript names for forensics (see WhisperSpec.IsConfigured).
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

// A spec pinned by URL instead of a HuggingFace revision is fully configured: the sha256
// still governs tamper-evidence, so an alternative catalog source with no HF commit SHA
// must not be rejected. Without this case, a validator that required Revision
// unconditionally would pass every other test here.
func TestConfig_Validate_WhisperSidecarEnabledURLWithoutRevisionPasses(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarURL = "https://example.com/ggml-base.en.bin"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "deadbeef"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	// WhisperSidecarRevision intentionally left empty: the URL locates the bytes.
	if err := cfg.Validate(); err != nil {
		t.Fatalf("enabled + URL-pinned (no revision) whisper sidecar must pass, got: %v", err)
	}
}

// Every missing field must be named, not just the first one found: an operator who is
// told one field at a time pays a validate-edit round trip per field. This is the test
// that fails if the remediation list ever stops being the same enumeration the
// configured/not-configured predicate is derived from. The message must also offer the
// other legitimate fix (turning the sidecar off), the way the bundled-chat rule offers
// "or choose a different route" - an operator who never wanted the sidecar should not be
// pushed into pinning a model.
func TestConfig_Validate_WhisperSidecarEnabledNamesEveryMissingField(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	// Both WhisperSidecarFile and WhisperSidecarSHA256 left empty.
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected coherence error: whisper sidecar enabled with no file and no sha256 pin")
	}
	for _, want := range []string{"voice.whisper_sidecar_file", "voice.whisper_sidecar_sha256"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error must name every missing field; %q missing from: %v", want, err)
		}
	}
	if !strings.Contains(err.Error(), "whisper_sidecar_enable = false") {
		t.Errorf("error must also offer disabling the sidecar as a fix; got: %v", err)
	}
}

// Disabled is not an error even when the pin is HALF filled in, which is the state an
// operator lands in mid-edit (repo pasted, nothing else yet). A fully empty disabled
// config would be indistinguishable from the default-config test, so it would not prove
// the enable flag is what gates the rule.
func TestConfig_Validate_WhisperSidecarDisabledPartiallyConfiguredPasses(t *testing.T) {
	cfg := DefaultConfig() // WhisperSidecarEnable defaults false.
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	// Every other pin field left empty: an incomplete spec that is never provisioned.
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled + partially configured whisper sidecar must pass, got: %v", err)
	}
}
