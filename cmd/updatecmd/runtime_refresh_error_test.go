package updatecmd

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// runtimeRefreshError is the fail-loud gate for runtime (embedder/voice)
// provisioning. The contract it pins: a present-but-broken artifact (downloaded,
// then failed verify/extract — the dylib-symlink incident) must fail loud so a
// degraded agent never reports a clean upgrade; an absent/transient asset stays a
// non-fatal warning so a routine upgrade isn't bricked by a registry outage.

func TestRuntimeRefreshError_NilWhenBothSucceed(t *testing.T) {
	if err := runtimeRefreshError(nil, nil, nil, nil); err != nil {
		t.Fatalf("want nil when both runtimes provisioned, got %v", err)
	}
}

func TestRuntimeRefreshError_LoudOnBrokenEmbedderArtifact(t *testing.T) {
	// Mirrors the production failure: a present, checksum-valid archive that the
	// extractor could not unpack (the dylib symlink it rejected).
	cause := errors.New(`unsupported voice runtime archive entry "./bin/libggml-cpu.0.dylib"`)
	embErr := fmt.Errorf("extract roboticus-embedder: %w", brokenRuntimeArtifact(cause))

	err := runtimeRefreshError(nil, embErr, nil, nil)
	if err == nil {
		t.Fatal("a present-but-broken embedder artifact must fail loud, not be swallowed")
	}
	if !errors.Is(err, cause) {
		t.Fatalf("must wrap the underlying cause for diagnosis, got %v", err)
	}
	if !strings.Contains(err.Error(), "embedder") {
		t.Fatalf("message must name the embedder runtime, got %q", err)
	}
}

// The whisper (bundled speech-to-text) sidecar is one of the four runtimes the gate covers, but its
// branch was exercised by zero tests: every call site passed nil for whisperErr, so deleting the
// {"whisper", whisperErr} candidate (or its errors.Is check) left every test green while a broken
// whisper artifact silently masqueraded as a clean upgrade. This pins the branch: a present-but-broken
// whisper artifact must fail the upgrade loud and name the whisper runtime.
func TestRuntimeRefreshError_LoudOnBrokenWhisperArtifact(t *testing.T) {
	cause := errors.New("whisper-server archive entry rejected")
	whisperErr := fmt.Errorf("extract whisper-server: %w", brokenRuntimeArtifact(cause))

	err := runtimeRefreshError(nil, nil, whisperErr, nil)
	if err == nil {
		t.Fatal("a present-but-broken whisper artifact must fail loud, not be swallowed")
	}
	if !errors.Is(err, cause) {
		t.Fatalf("must wrap the underlying cause for diagnosis, got %v", err)
	}
	if !strings.Contains(err.Error(), "whisper") {
		t.Fatalf("message must name the whisper runtime, got %q", err)
	}
}

// The macOS Speech helper (on-device transcription) is the fourth runtime the gate covers, and like
// whisper its branch had no test. A broken speech helper artifact must fail the upgrade loud and name
// the speech runtime; deleting the {"speech", speechErr} candidate or swapping its name string is
// caught here.
func TestRuntimeRefreshError_LoudOnBrokenSpeechArtifact(t *testing.T) {
	cause := errors.New("speech helper failed code-signing verification")
	speechErr := fmt.Errorf("provision speech helper: %w", brokenRuntimeArtifact(cause))

	err := runtimeRefreshError(nil, nil, nil, speechErr)
	if err == nil {
		t.Fatal("a present-but-broken speech helper artifact must fail loud, not be swallowed")
	}
	if !errors.Is(err, cause) {
		t.Fatalf("must wrap the underlying cause for diagnosis, got %v", err)
	}
	if !strings.Contains(err.Error(), "speech") {
		t.Fatalf("message must name the speech runtime, got %q", err)
	}
}

// An absent whisper/speech asset (a platform with no packaged whisper-server, or the macOS Speech
// helper off darwin) is the resilient default: warn, do not fail the upgrade. This pins that the two
// new branches share the embedder/voice absent-asset convention rather than fataling on a missing
// artifact.
func TestRuntimeRefreshError_QuietOnAbsentWhisperAndSpeech(t *testing.T) {
	absentWhisper := errors.New("no packaged whisper-server for this platform")
	absentSpeech := errors.New("macOS Speech helper is darwin-only")
	if err := runtimeRefreshError(nil, nil, absentWhisper, absentSpeech); err != nil {
		t.Fatalf("absent whisper/speech assets must NOT fail the upgrade, got %v", err)
	}
}

func TestRuntimeRefreshError_QuietOnAbsentAsset(t *testing.T) {
	// An asset simply not published for this platform/release is the resilient
	// default-mode case: warn, don't fail the whole upgrade.
	absent := fmt.Errorf(`release v9 missing required asset %q`, "roboticus-embedder-9-darwin-arm64.tar.gz")
	if err := runtimeRefreshError(nil, absent, nil, nil); err != nil {
		t.Fatalf("an absent/transient asset must NOT fail the upgrade, got %v", err)
	}
}

func TestRuntimeRefreshError_WrapsBothBroken(t *testing.T) {
	vErr := fmt.Errorf("extract voice: %w", brokenRuntimeArtifact(errors.New("voice boom")))
	embErr := fmt.Errorf("extract embedder: %w", brokenRuntimeArtifact(errors.New("embedder boom")))
	err := runtimeRefreshError(vErr, embErr, nil, nil)
	if err == nil {
		t.Fatal("want non-nil when both runtimes are broken")
	}
	if !strings.Contains(err.Error(), "voice") || !strings.Contains(err.Error(), "embedder") {
		t.Fatalf("message must name both failed runtimes, got %q", err)
	}
}
