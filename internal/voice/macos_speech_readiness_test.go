package voice

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// withFakeMacOSSpeechStatus swaps the readiness status probe for a fake for one test, so the
// authorization and on-device classification can be exercised on any host - the real probe
// needs macOS, a helper binary, and a TCC grant nothing headless can produce.
func withFakeMacOSSpeechStatus(t *testing.T, status MacOSSpeechStatus, probeErr error) {
	t.Helper()
	previous := macOSSpeechReadinessProbe
	macOSSpeechReadinessProbe = func(context.Context, Config) (MacOSSpeechStatus, error) {
		return status, probeErr
	}
	t.Cleanup(func() { macOSSpeechReadinessProbe = previous })
}

func macOSSpeechReadinessProblems(t *testing.T) []BackendProblem {
	t.Helper()
	cfg := Config{Enabled: true, STTBackend: BackendMacOSSpeech}
	var out []BackendProblem
	for _, p := range LocalBackendProblems(context.Background(), cfg) {
		if p.Backend == BackendMacOSSpeech {
			out = append(out, p)
		}
	}
	return out
}

// TestMacOSSpeechReadiness_ReportsUnauthorized is requirement 6 for the mac helper: readiness
// must report a problem when Speech Recognition is not granted, from the helper's no-prompt
// status mode rather than from the binary merely existing.
func TestMacOSSpeechReadiness_ReportsUnauthorized(t *testing.T) {
	withFakeMacOSSpeechStatus(t, MacOSSpeechStatus{Authorization: MacOSSpeechDenied, OnDeviceAvailable: true, Locale: "en-US"}, nil)
	problems := macOSSpeechReadinessProblems(t)
	if len(problems) == 0 {
		t.Fatal("expected a readiness problem when Speech Recognition is denied")
	}
	if !strings.Contains(strings.ToLower(problems[0].Detail), "speech recognition") {
		t.Fatalf("problem detail %q must name Speech Recognition", problems[0].Detail)
	}
}

// TestMacOSSpeechReadiness_ReportsOnDeviceUnavailable proves readiness catches the case that
// on-device recognition is unavailable for the locale even when authorized: the helper would
// refuse rather than use Apple's servers, so local transcription is unavailable and must be
// reported.
func TestMacOSSpeechReadiness_ReportsOnDeviceUnavailable(t *testing.T) {
	withFakeMacOSSpeechStatus(t, MacOSSpeechStatus{Authorization: MacOSSpeechAuthorized, OnDeviceAvailable: false, Locale: "en-US"}, nil)
	problems := macOSSpeechReadinessProblems(t)
	if len(problems) == 0 {
		t.Fatal("expected a readiness problem when on-device recognition is unavailable")
	}
	if !strings.Contains(strings.ToLower(problems[0].Detail), "on-device") {
		t.Fatalf("problem detail %q must name on-device availability", problems[0].Detail)
	}
}

// TestMacOSSpeechReadiness_CleanWhenAuthorizedAndOnDevice pins the healthy state: an authorized
// recognizer with an on-device locale model reports NO problem, so a working box is not flagged.
func TestMacOSSpeechReadiness_CleanWhenAuthorizedAndOnDevice(t *testing.T) {
	withFakeMacOSSpeechStatus(t, MacOSSpeechStatus{Authorization: MacOSSpeechAuthorized, OnDeviceAvailable: true, Locale: "en-US"}, nil)
	if problems := macOSSpeechReadinessProblems(t); len(problems) != 0 {
		t.Fatalf("authorized + on-device must be clean, got %d problems: %+v", len(problems), problems)
	}
}

// TestMacOSSpeechReadiness_ProbeErrorReported proves a probe that cannot run (helper missing,
// spawn failure) becomes a reported problem carrying the error, never a silent pass.
func TestMacOSSpeechReadiness_ProbeErrorReported(t *testing.T) {
	withFakeMacOSSpeechStatus(t, MacOSSpeechStatus{}, errors.New("roboticus-speech not found on PATH"))
	problems := macOSSpeechReadinessProblems(t)
	if len(problems) == 0 || !strings.Contains(problems[0].Detail, "not found") {
		t.Fatalf("expected the probe error surfaced as a problem, got %+v", problems)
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
