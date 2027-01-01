package voice

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/textutil"
)

const (
	// macOSSpeechStatusSubcommand asks the helper for authorization + on-device
	// availability WITHOUT triggering the OS permission prompt. It reads
	// SFSpeechRecognizer.authorizationStatus() (which does not prompt), never
	// requestAuthorization, so readiness and the pre-authorization warning can see
	// not_determined and warn the operator BEFORE any transcription pops the dialog.
	macOSSpeechStatusSubcommand = "status"

	// macOSSpeechStatusTimeout bounds the no-prompt status probe. It is short because the
	// helper only reads a cached authorization value and a locale capability flag; a probe
	// that stalls past this must become a reported problem rather than hang a readiness or
	// maintenance pass. Matches the other recurring capability probe bounds.
	macOSSpeechStatusTimeout = 5 * time.Second

	// The authorization states the helper reports, mirroring SFSpeechRecognizerAuthorizationStatus.
	MacOSSpeechAuthorized    = "authorized"
	MacOSSpeechDenied        = "denied"
	MacOSSpeechRestricted    = "restricted"
	MacOSSpeechNotDetermined = "not_determined"
)

// MacOSSpeechStatus is what the helper's status mode reports: whether Speech Recognition is
// authorized, whether on-device recognition is available for the locale, and which locale it
// probed. It is the real-capability answer requirement 6 requires, not "does the binary exist".
type MacOSSpeechStatus struct {
	Authorization     string
	OnDeviceAvailable bool
	Locale            string
}

// Authorized reports whether the operator has granted Speech Recognition. Any other state
// (denied, restricted, or not_determined) means on-device transcription cannot run yet.
func (s MacOSSpeechStatus) Authorized() bool { return s.Authorization == MacOSSpeechAuthorized }

// macOSSpeechStatusJSON is the status JSON the helper prints on stdout.
type macOSSpeechStatusJSON struct {
	Authorization     string `json:"authorization"`
	OnDeviceAvailable bool   `json:"on_device_available"`
	Locale            string `json:"locale"`
}

// macOSSpeechReadinessProbe is the seam over the real resolve-and-status-probe, so readiness
// and the mechanic can be exercised with a fake status on hosts that are not a granted Mac.
// The real probe needs macOS and a helper binary; the fake needs neither.
var macOSSpeechReadinessProbe = probeMacOSSpeechReadiness

// runMacOSSpeechHelperFn is the seam over the disclaim-spawn of the helper, so the status
// probe's argument construction (does it forward the operator's configured locale?) can be
// asserted headlessly without a macOS host or a real helper binary.
var runMacOSSpeechHelperFn = runMacOSSpeechHelper

// ProbeMacOSSpeechReadiness resolves the helper and runs its status mode, returning the
// authorization + on-device availability it reports. It is THE single macOS Speech readiness probe:
// the mechanic's checkMacOSSpeechAuthorization owns it and classifies the result into operator
// findings. Any standalone readiness consumer calls it directly rather than through
// LocalBackendProblems, so the box is probed once and every surface agrees.
func ProbeMacOSSpeechReadiness(ctx context.Context, cfg Config) (MacOSSpeechStatus, error) {
	return macOSSpeechReadinessProbe(ctx, cfg)
}

func probeMacOSSpeechReadiness(ctx context.Context, cfg Config) (MacOSSpeechStatus, error) {
	// The helper has no operator-configured path: it is resolved on PATH and, once the
	// installer runs (Task 5), from the bundled runtime directory ResolveMacOSSpeechExecutable
	// searches. An empty argument means "discover it", exactly as the transcriber does.
	exe, err := ResolveMacOSSpeechExecutable("")
	if err != nil {
		return MacOSSpeechStatus{}, err
	}
	// Probe the operator's ACTUAL configured locale, not the helper's en-US default: the
	// transcription path checks on-device availability for cfg.STTLocale (macos_speech.go
	// Transcribe), so a readiness/mechanic probe that ignored it could disagree with the
	// real path about whether local speech-to-text can run.
	return runMacOSSpeechStatus(ctx, exe, cfg.STTLocale)
}

// runMacOSSpeechStatus invokes `roboticus-speech status --locale <locale>` (no audio) and parses
// the no-prompt status JSON. An empty locale falls through to the helper's default. A non-zero exit
// or unparseable output is a classified failure, never a fabricated "authorized" verdict.
func runMacOSSpeechStatus(ctx context.Context, exe, locale string) (MacOSSpeechStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, macOSSpeechStatusTimeout)
	defer cancel()

	dir, err := core.NewCaptureTempDir("macos-speech-status")
	if err != nil {
		return MacOSSpeechStatus{}, classify(FailureBackendFailed, fmt.Errorf("create macOS Speech status temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	args := []string{macOSSpeechStatusSubcommand}
	if strings.TrimSpace(locale) != "" {
		args = append(args, macOSSpeechLocaleFlag, strings.TrimSpace(locale))
	}
	stdout, stderr, exitCode, err := runMacOSSpeechHelperFn(ctx, exe, args, dir)
	if err != nil {
		return MacOSSpeechStatus{}, err
	}
	if exitCode != 0 {
		return MacOSSpeechStatus{}, classify(FailureBackendFailed, fmt.Errorf("macOS Speech status probe failed (exit %d): %s", exitCode, textutil.TruncateBytes(strings.TrimSpace(string(stderr)), macOSSpeechStderrMax)))
	}
	var raw macOSSpeechStatusJSON
	if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(string(stdout))), &raw); jsonErr != nil {
		return MacOSSpeechStatus{}, classify(FailureBackendFailed, fmt.Errorf("decode macOS Speech status output: %w: %s", jsonErr, textutil.TruncateBytes(strings.TrimSpace(string(stdout)), macOSSpeechStderrMax)))
	}
	return MacOSSpeechStatus{
		Authorization:     strings.TrimSpace(raw.Authorization),
		OnDeviceAvailable: raw.OnDeviceAvailable,
		Locale:            strings.TrimSpace(raw.Locale),
	}, nil
}
