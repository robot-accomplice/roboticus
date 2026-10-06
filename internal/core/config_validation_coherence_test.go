package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// enableWhisperSidecarPrerequisites satisfies the two conditions an enabled sidecar
// needs before the PINNING rule is even reachable: voice must be on, and the platform
// must be one the release packages a whisper-server for. The pinning tests are about the
// spec, not about which machine runs them, so both are pinned here rather than left to
// the host - otherwise every spec test below is green on CI's linux and red on a
// maintainer's mac.
func enableWhisperSidecarPrerequisites(t *testing.T, cfg *Config) {
	t.Helper()
	cfg.Voice.Enabled = true
	setWhisperSidecarPackaged(t, true)
}

// setWhisperSidecarPackaged forces the platform predicate for one test and restores it
// afterwards, so both branches of the packaging rule are exercised on every platform.
func setWhisperSidecarPackaged(t *testing.T, packaged bool) {
	t.Helper()
	previous := whisperSidecarPackaged
	whisperSidecarPackaged = func() bool { return packaged }
	t.Cleanup(func() { whisperSidecarPackaged = previous })
}

// installWhisperSidecarBinary puts a whisper-server exactly where the daemon looks for
// this config's instance, and points the config's instance dir at a temp directory so
// the test never touches the operator's real one.
func installWhisperSidecarBinary(t *testing.T, cfg *Config) {
	t.Helper()
	dir := t.TempDir()
	cfg.Database.Path = filepath.Join(dir, "state.db")
	binPath := WhisperSidecarBinaryPath(dir)
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatalf("mkdir whisper bin dir: %v", err)
	}
	if err := os.WriteFile(binPath, []byte("whisper-server"), 0o755); err != nil {
		t.Fatalf("write whisper-server: %v", err)
	}
}

// A whisper sidecar enabled with a fully pinned spec is coherent and must pass. This is
// the positive-path companion to the rejection cases below: the coherence rule must not
// misfire on a valid, fully-configured sidecar.
func TestConfig_Validate_WhisperSidecarEnabledConfiguredPasses(t *testing.T) {
	cfg := DefaultConfig()
	enableWhisperSidecarPrerequisites(t, &cfg)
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

// The whisper-sidecar analogue of the v1.6.0 bundled-chat littlelamb footgun (KOP-36 (#268) part
// 2): enabling the sidecar without a usable pinned spec must fail validation fast+loud at
// config time, not surface later as a runtime timeout when the sidecar can't provision.
func TestConfig_Validate_WhisperSidecarEnabledMissingSHA256Rejected(t *testing.T) {
	cfg := DefaultConfig()
	enableWhisperSidecarPrerequisites(t, &cfg)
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
	enableWhisperSidecarPrerequisites(t, &cfg)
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
	enableWhisperSidecarPrerequisites(t, &cfg)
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
	enableWhisperSidecarPrerequisites(t, &cfg)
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

// The sidecar is a voice backend, so enabling it while [voice].enabled is false is
// incoherent in the way that costs the most: the daemon would provision a 150-500MB
// model, spawn whisper-server and bind two loopback ports, while readiness,
// LocalBackendProblems and the mechanic all return early on voice.enabled and report
// NOTHING about any of it. The config surface is where that is caught, and the message
// has to name the flag an operator must flip.
func TestConfig_Validate_WhisperSidecarEnabledWithVoiceDisabledRejected(t *testing.T) {
	cfg := DefaultConfig()
	setWhisperSidecarPackaged(t, true)
	cfg.Voice.Enabled = false
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "deadbeef"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected coherence error: whisper sidecar enabled while voice is disabled")
	}
	if !strings.Contains(err.Error(), "voice.enabled = true") {
		t.Errorf("error must name the gate the operator has to satisfy; got: %v", err)
	}
}

// On a platform no release packages a whisper-server for, enabling the sidecar does not
// degrade speech-to-text - it removes it, because an enabled sidecar IS the transcriber
// and nothing falls back. The config surface must refuse to advertise a capability that
// cannot exist here rather than let an operator turn transcription off by following the
// documentation.
func TestConfig_Validate_WhisperSidecarEnabledUnpackagedPlatformRejected(t *testing.T) {
	cfg := DefaultConfig()
	setWhisperSidecarPackaged(t, false)
	cfg.Database.Path = filepath.Join(t.TempDir(), "state.db") // no whisper-server installed
	cfg.Voice.Enabled = true
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "deadbeef"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected coherence error: whisper sidecar enabled where no whisper-server is packaged or installed")
	}
	if !strings.Contains(err.Error(), WhisperServerBinaryName) {
		t.Errorf("error must name the binary and where it is expected; got: %v", err)
	}
}

// The packaging rule refuses a capability that CANNOT exist, never one that demonstrably
// does. An operator who built whisper-server themselves and put it where the daemon
// looks has proven the capability exists on this box, so the refusal must lift; without
// this case the rule would be indistinguishable from a blanket platform ban.
func TestConfig_Validate_WhisperSidecarEnabledUnpackagedPlatformWithInstalledBinaryPasses(t *testing.T) {
	cfg := DefaultConfig()
	setWhisperSidecarPackaged(t, false)
	installWhisperSidecarBinary(t, &cfg)
	cfg.Voice.Enabled = true
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "deadbeef"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("an installed whisper-server must satisfy the packaging rule, got: %v", err)
	}
}

// setVoiceBackendGOOS forces the platform the voice-backend coherence check sees, so both
// the darwin and non-darwin branches of the macos_speech rule run on every host.
func setVoiceBackendGOOS(t *testing.T, goos string) {
	t.Helper()
	previous := voiceBackendGOOS
	voiceBackendGOOS = goos
	t.Cleanup(func() { voiceBackendGOOS = previous })
}

// The macOS Speech helper wraps Apple's SFSpeechRecognizer, which exists only on macOS, so
// selecting the macos_speech backend on any other platform names a backend that can never
// run there. Config validation must refuse it rather than let it fail at the moment someone
// speaks - the same fail-at-validate-time rule the whisper packaging check enforces.
func TestConfig_Validate_MacOSSpeechOnNonDarwinRejected(t *testing.T) {
	cfg := DefaultConfig()
	setVoiceBackendGOOS(t, "linux")
	cfg.Voice.Enabled = true
	cfg.Voice.STTBackend = "macos_speech"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected coherence error: macos_speech selected on a non-darwin platform")
	}
	if !strings.Contains(err.Error(), "macos_speech") || !strings.Contains(strings.ToLower(err.Error()), "macos") {
		t.Errorf("error must name the backend and that it is macOS-only; got: %v", err)
	}
}

// A Linux/Windows config carrying a leftover stt_backend=macos_speech while voice is OFF must
// pass validation: the field is completely inert with voice disabled (voice.ConfigFromCore and
// every readiness/mechanic surface only read STTBackend when Enabled is true), so failing here
// would brick a valid disabled-voice config on the wrong platform. This mirrors the voice.enabled
// gate the whisper_sidecar_enable rule uses. The same config with voice ON must still be rejected.
func TestConfig_Validate_MacOSSpeechOnNonDarwinPassesWhenVoiceDisabled(t *testing.T) {
	setVoiceBackendGOOS(t, "linux")
	cfg := DefaultConfig()
	cfg.Voice.Enabled = false
	cfg.Voice.STTBackend = "macos_speech"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("macos_speech is inert while voice is disabled; validation must pass on non-darwin, got: %v", err)
	}
	cfg.Voice.Enabled = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected coherence error once voice is enabled with macos_speech on a non-darwin platform")
	}
}

// On darwin the macos_speech backend is exactly the intended local speech-to-text engine,
// so the platform rule must not reject it there; the aliases that resolve to it must pass too.
func TestConfig_Validate_MacOSSpeechOnDarwinAccepted(t *testing.T) {
	setVoiceBackendGOOS(t, "darwin")
	for _, backend := range []string{"macos_speech", "macos-speech", "darwin_speech"} {
		cfg := DefaultConfig()
		cfg.Voice.Enabled = true
		cfg.Voice.STTBackend = backend
		if err := cfg.Validate(); err != nil {
			t.Fatalf("macos_speech backend %q must be accepted on darwin, got: %v", backend, err)
		}
	}
}
