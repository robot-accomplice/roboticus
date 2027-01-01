package voice

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// TestResolveMacOSSpeechExecutable_PrefersBundledInstallPath proves discovery finds the helper
// where `roboticus upgrade` installs it (<ConfigDir>/speech/bin/roboticus-speech) without the
// operator putting it on PATH. If the resolver and the installer disagreed on this path, an
// installed helper would resolve as missing and the backend would fail at the moment someone speaks.
func TestResolveMacOSSpeechExecutable_PrefersBundledInstallPath(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	bundled := core.SpeechHelperBinaryPath(core.ConfigDir())
	if err := os.MkdirAll(filepath.Dir(bundled), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundled, []byte("fake helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveMacOSSpeechExecutable("")
	if err != nil {
		t.Fatalf("ResolveMacOSSpeechExecutable: %v", err)
	}
	if got != bundled {
		t.Fatalf("resolved %q, want the bundled install path %q", got, bundled)
	}
}

// TestNormalizeLocalBackend_DarwinIsMacOSSpeech pins the platform-aware meaning of the
// generic "local" speech backend: whisper.cpp publishes no macOS whisper-server, so on
// darwin the local speech-to-text engine is Apple's on-device recognizer (the helper),
// and everywhere else it stays whisper.cpp. This is what keeps a mac operator who asks
// for "local" STT from selecting a backend that has no binary on their platform.
func TestNormalizeLocalBackend_DarwinIsMacOSSpeech(t *testing.T) {
	if got := normalizeLocalBackend("darwin"); got != BackendMacOSSpeech {
		t.Fatalf("normalizeLocalBackend(darwin) = %q, want %q", got, BackendMacOSSpeech)
	}
	for _, goos := range []string{"linux", "windows"} {
		if got := normalizeLocalBackend(goos); got != BackendWhisperCPP {
			t.Fatalf("normalizeLocalBackend(%q) = %q, want %q", goos, got, BackendWhisperCPP)
		}
	}
}

// TestNormalizeBackend_LocalAliasIsPlatformAware proves the generic "local" alias resolves
// to this box's local engine, while a caller who NAMES whisper (whisper.cpp, local_whisper)
// always gets whisper.cpp regardless of platform - naming the engine is an explicit choice
// the platform gate must not override.
func TestNormalizeBackend_LocalAliasIsPlatformAware(t *testing.T) {
	if got, want := NormalizeBackend(BackendAliasLocal), normalizeLocalBackend(runtime.GOOS); got != want {
		t.Fatalf("NormalizeBackend(local) = %q, want the platform local backend %q", got, want)
	}
	for _, raw := range []string{BackendWhisperCPP, BackendAliasLocalWhisper, BackendAliasWhisperCPPBare, BackendAliasWhisperCPPDash} {
		if got := NormalizeBackend(raw); got != BackendWhisperCPP {
			t.Fatalf("NormalizeBackend(%q) = %q, want %q (an explicitly named engine is not platform-gated)", raw, got, BackendWhisperCPP)
		}
	}
}

// TestCoreMacOSSpeechSpellings_NormalizeToTheBackend pins core's config-validate-time
// recognizer (core.MacOSSpeechSelectionSpellings, which the macOS-only coherence rule uses)
// against voice's canonical normalization: every spelling core treats as macos_speech must
// normalize to BackendMacOSSpeech here. Otherwise an alias could be added to one side and the
// platform rule would silently stop catching it.
func TestCoreMacOSSpeechSpellings_NormalizeToTheBackend(t *testing.T) {
	for _, spelling := range core.MacOSSpeechSelectionSpellings {
		if got := NormalizeBackend(spelling); got != BackendMacOSSpeech {
			t.Fatalf("core recognizes %q as macos_speech, but NormalizeBackend(%q) = %q, want %q", spelling, spelling, got, BackendMacOSSpeech)
		}
	}
}

// TestConfigFromCore_CarriesSTTLocale pins the config-to-runtime wiring of the recognizer
// locale: an operator who sets a non-English recognizer locale in [voice] must have it
// reach the voice runtime config, which then hands it to the helper's --locale argument.
func TestConfigFromCore_CarriesSTTLocale(t *testing.T) {
	var cfg core.Config
	cfg.Voice.STTLocale = "fr-FR"
	if got := ConfigFromCore(cfg).STTLocale; got != "fr-FR" {
		t.Fatalf("ConfigFromCore().STTLocale = %q, want the operator-configured locale", got)
	}
}

// TestMacOSSpeechTranscribe_PassesConfiguredLocale proves the configured locale reaches the
// helper's --locale argument end to end: the fake helper echoes back the locale it was
// invoked with, and the transcript must carry the operator's choice rather than the en-US
// default.
func TestMacOSSpeechTranscribe_PassesConfiguredLocale(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the macOS Speech transcriber shells out through the darwin disclaim-spawn path")
	}
	// Args are: transcribe --locale <bcp47> <audiofile>, so $3 is the locale flag value.
	fake := writeMacOSSpeechFake(t, `#!/bin/sh
printf '{"text":"loc=%s","engine":"macos-speech","recognizer":"SFSpeechRecognizer","on_device":true,"locale":"%s"}\n' "$3" "$3"
`)
	transcriber, err := NewMacOSSpeechTranscriber(MacOSSpeechConfig{ExecutablePath: fake, Locale: "fr-FR"})
	if err != nil {
		t.Fatalf("NewMacOSSpeechTranscriber: %v", err)
	}
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{Audio: []byte("wav bytes"), Format: AudioWav})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if result.Language != "fr-FR" {
		t.Fatalf("language = %q, want the configured locale fr-FR", result.Language)
	}
	if result.Text != "loc=fr-FR" {
		t.Fatalf("text = %q, want the helper to have received --locale fr-FR", result.Text)
	}
}
