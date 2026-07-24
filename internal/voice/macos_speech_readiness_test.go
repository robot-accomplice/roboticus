package voice

import (
	"context"
	"strings"
	"testing"
)

// The macOS Speech readiness surface is owned solely by the mechanic's checkMacOSSpeechAuthorization
// (its status classification, probe-error, and declines-when-a-whisper-sidecar-owns-STT cases are
// covered in internal/mechanic/capability_speech_test.go). LocalBackendProblems does NOT probe
// macos_speech - the test below pins that, so the duplicate spawn cannot return.

// TestLocalBackendProblems_DoesNotProbeMacOSSpeech pins the single-authoritative-surface fix: the
// mechanic's LocalBackendProblems path must not spawn the Speech helper (that was a duplicate probe
// discarded by its only caller). If macos_speech readiness re-enters this surface, the probe seam
// fires and the count is non-zero.
func TestLocalBackendProblems_DoesNotProbeMacOSSpeech(t *testing.T) {
	probes := 0
	previous := macOSSpeechReadinessProbe
	macOSSpeechReadinessProbe = func(context.Context, Config) (MacOSSpeechStatus, error) {
		probes++
		return MacOSSpeechStatus{Authorization: MacOSSpeechAuthorized, OnDeviceAvailable: true, Locale: "en-US"}, nil
	}
	t.Cleanup(func() { macOSSpeechReadinessProbe = previous })

	_ = LocalBackendProblems(context.Background(), Config{Enabled: true, STTBackend: BackendMacOSSpeech})
	if probes != 0 {
		t.Fatalf("LocalBackendProblems probed the macOS Speech helper %d time(s); it must not - the mechanic owns that one probe", probes)
	}
}

// TestRunMacOSSpeechStatus_ForwardsConfiguredLocale pins the fix for the readiness/status probe
// ignoring the operator's stt_locale: the status subcommand must be invoked with --locale <locale>
// so the helper checks on-device availability for the SAME locale the transcription path uses. It
// swaps the helper spawn for a fake that records the args, so the forwarding is provable headlessly.
func TestRunMacOSSpeechStatus_ForwardsConfiguredLocale(t *testing.T) {
	var gotArgs []string
	previous := runMacOSSpeechHelperFn
	runMacOSSpeechHelperFn = func(_ context.Context, _ string, args []string, _ string) ([]byte, []byte, int, error) {
		gotArgs = args
		return []byte(`{"authorization":"authorized","on_device_available":true,"locale":"fr-FR"}`), nil, 0, nil
	}
	t.Cleanup(func() { runMacOSSpeechHelperFn = previous })

	if _, err := runMacOSSpeechStatus(context.Background(), "roboticus-speech", "fr-FR"); err != nil {
		t.Fatalf("runMacOSSpeechStatus returned error: %v", err)
	}
	want := []string{macOSSpeechStatusSubcommand, macOSSpeechLocaleFlag, "fr-FR"}
	if strings.Join(gotArgs, " ") != strings.Join(want, " ") {
		t.Fatalf("status invoked with args %v, want the configured locale forwarded as %v", gotArgs, want)
	}
}

// TestRunMacOSSpeechStatus_OmitsLocaleFlagWhenUnset proves an empty locale falls through to the
// helper's own default rather than passing a bare or empty --locale value.
func TestRunMacOSSpeechStatus_OmitsLocaleFlagWhenUnset(t *testing.T) {
	var gotArgs []string
	previous := runMacOSSpeechHelperFn
	runMacOSSpeechHelperFn = func(_ context.Context, _ string, args []string, _ string) ([]byte, []byte, int, error) {
		gotArgs = args
		return []byte(`{"authorization":"authorized","on_device_available":true,"locale":"en-US"}`), nil, 0, nil
	}
	t.Cleanup(func() { runMacOSSpeechHelperFn = previous })

	if _, err := runMacOSSpeechStatus(context.Background(), "roboticus-speech", ""); err != nil {
		t.Fatalf("runMacOSSpeechStatus returned error: %v", err)
	}
	if strings.Join(gotArgs, " ") != macOSSpeechStatusSubcommand {
		t.Fatalf("status invoked with args %v, want only %q when no locale is configured", gotArgs, macOSSpeechStatusSubcommand)
	}
}
