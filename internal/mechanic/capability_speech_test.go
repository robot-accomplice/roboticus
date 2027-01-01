package mechanic

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/voice"
)

// stubMacOSSpeechStatus replaces the buildMacOSSpeechStatus seam with a fixed status/error for one
// test, so the authorization finding can be exercised without macOS, a helper binary, or a TCC
// grant. The original is restored on cleanup.
func stubMacOSSpeechStatus(t *testing.T, status voice.MacOSSpeechStatus, probeErr error) {
	t.Helper()
	orig := buildMacOSSpeechStatus
	buildMacOSSpeechStatus = func(context.Context, voice.Config) (voice.MacOSSpeechStatus, error) {
		return status, probeErr
	}
	t.Cleanup(func() { buildMacOSSpeechStatus = orig })
}

// macOSSpeechConfig is voice enabled with macos_speech as the selected transcriber - the only state
// in which the recognizer's authorization is this check's concern.
func macOSSpeechConfig() core.Config {
	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	cfg.Voice.STTBackend = voice.BackendMacOSSpeech
	return cfg
}

// WHY: an installed but UNGRANTED recognizer is the finding this check exists for. The generic
// backend check would say "install the backend", which is wrong: the helper is installed, the fix
// is a System Settings permission grant. The finding must name that grant.
func TestCheckMacOSSpeechAuthorization_ReportsUngrantedRecognizer(t *testing.T) {
	stubMacOSSpeechStatus(t, voice.MacOSSpeechStatus{Authorization: voice.MacOSSpeechDenied, OnDeviceAvailable: true, Locale: "en-US"}, nil)

	cfg := macOSSpeechConfig()
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMacOSSpeechAuthorization(context.Background(), &report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("want one grant-permission finding, got %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Remediation, "System Settings") {
		t.Errorf("remediation = %q, want it to name the System Settings grant", report.Proposed[0].Remediation)
	}
	if !analysis.SpeechAuthChecked {
		t.Errorf("SpeechAuthChecked = false, want true: the check ran")
	}
}

// WHY: on-device unavailability is a distinct finding: even when authorized, a locale with no
// on-device model makes the helper refuse rather than use Apple's servers, and the operator needs
// to know local transcription is off and why.
func TestCheckMacOSSpeechAuthorization_ReportsOnDeviceUnavailable(t *testing.T) {
	stubMacOSSpeechStatus(t, voice.MacOSSpeechStatus{Authorization: voice.MacOSSpeechAuthorized, OnDeviceAvailable: false, Locale: "fr-FR"}, nil)

	cfg := macOSSpeechConfig()
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMacOSSpeechAuthorization(context.Background(), &report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("want one on-device finding, got %+v", report.Proposed)
	}
	if !strings.Contains(strings.ToLower(report.Proposed[0].Summary), "on-device") {
		t.Errorf("summary = %q, want it to name on-device availability", report.Proposed[0].Summary)
	}
}

// WHY: a granted recognizer with an on-device model must produce no finding, and must record it was
// checked and found sound, so a working box is not flagged.
func TestCheckMacOSSpeechAuthorization_CleanWhenGranted(t *testing.T) {
	stubMacOSSpeechStatus(t, voice.MacOSSpeechStatus{Authorization: voice.MacOSSpeechAuthorized, OnDeviceAvailable: true, Locale: "en-US"}, nil)

	cfg := macOSSpeechConfig()
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMacOSSpeechAuthorization(context.Background(), &report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("granted + on-device must be clean, got %+v", report.Proposed)
	}
	if !analysis.SpeechAuthChecked {
		t.Errorf("SpeechAuthChecked = false, want true: the check ran even when it found nothing")
	}
}

// WHY (standard 3): when macos_speech is NOT the selected backend, the recognizer's authorization
// is irrelevant, so the check declines rather than probing or reporting. SpeechAuthChecked stays
// false to distinguish "not this backend" from "checked and clean".
func TestCheckMacOSSpeechAuthorization_DeclinesWhenNotSelected(t *testing.T) {
	stubMacOSSpeechStatus(t, voice.MacOSSpeechStatus{Authorization: voice.MacOSSpeechDenied}, nil)

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	cfg.Voice.STTBackend = "openai"
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMacOSSpeechAuthorization(context.Background(), &report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("macos_speech is not selected, want no finding; got %+v", report.Proposed)
	}
	if analysis.SpeechAuthChecked {
		t.Errorf("SpeechAuthChecked = true, want false: the check declined because macos_speech is not selected")
	}
}

// WHY: checkMacOSSpeechAuthorization is exercised directly above, but production never calls it
// directly -- capabilityDomain.Repair wires it in. A suite that only calls the check would stay
// green if that wiring were deleted, silently dropping the recognizer check from the real Repair
// path. This drives Repair end-to-end so the wiring itself is pinned (the "wire pinned by no test"
// lesson).
func TestCapability_RepairReportsTheMacOSSpeechFindingEndToEnd(t *testing.T) {
	stubMacOSSpeechStatus(t, voice.MacOSSpeechStatus{Authorization: voice.MacOSSpeechNotDetermined, OnDeviceAvailable: true}, nil)

	store, _, ctx := capabilityFixture(t, 0)
	cfg := macOSSpeechConfig()

	report, err := (capabilityDomain{store: store, cfg: &cfg}).Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	a := report.Detail.(CapabilityAnalysis)
	if !a.SpeechAuthChecked {
		t.Errorf("SpeechAuthChecked = false, want true: Repair must run the mac Speech authorization check")
	}
	found := false
	for _, act := range report.Proposed {
		if strings.Contains(act.Remediation, "Speech Recognition") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Repair's Proposed actions do not include the mac Speech grant finding; got %+v", report.Proposed)
	}
}

// WHY: an enabled whisper sidecar IS the transcriber (voice.configureTranscriber selects it
// unconditionally), so macos_speech is not on the transcription path even when stt_backend still
// names it. Reporting a Speech Recognition problem then would be a phantom finding for a backend
// nothing uses -- and would make this check disagree with the readiness surface. The guard must
// decline. Removing `if WhisperSidecarEnable { return }` makes this RED.
func TestCheckMacOSSpeechAuthorization_DeclinesWhenWhisperSidecarOwnsSTT(t *testing.T) {
	stubMacOSSpeechStatus(t, voice.MacOSSpeechStatus{Authorization: voice.MacOSSpeechDenied}, nil)

	cfg := macOSSpeechConfig()
	cfg.Voice.WhisperSidecarEnable = true
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMacOSSpeechAuthorization(context.Background(), &report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("an enabled whisper sidecar owns STT; macos_speech must not be flagged, got %+v", report.Proposed)
	}
	if analysis.SpeechAuthChecked {
		t.Errorf("SpeechAuthChecked = true, want false: the check declined because the whisper sidecar owns transcription")
	}
}

// WHY: a helper that cannot be probed at all (missing binary, spawn failure) must still surface as
// a finding, never a silent pass -- the operator configured macos_speech and it is not working.
func TestCheckMacOSSpeechAuthorization_ProbeErrorReported(t *testing.T) {
	stubMacOSSpeechStatus(t, voice.MacOSSpeechStatus{}, errors.New("roboticus-speech not found on PATH"))

	cfg := macOSSpeechConfig()
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMacOSSpeechAuthorization(context.Background(), &report, &analysis)

	if len(report.Proposed) != 1 || !strings.Contains(report.Proposed[0].Summary, "not found") {
		t.Fatalf("expected the probe error surfaced as a finding, got %+v", report.Proposed)
	}
}
