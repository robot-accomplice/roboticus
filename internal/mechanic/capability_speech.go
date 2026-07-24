// capability_speech.go -- the MACOS-SPEECH half of the capability domain, split from
// capability_backends.go because the macOS on-device Speech helper's failure is a TCC PERMISSION
// question, not a missing-install one, and it needs a different actionable finding.
//
// The generic local-speech check (checkLocalSpeechBackends) reports "install the backend", which is
// the wrong instruction for a recognizer that IS installed but not authorized: the fix is granting
// Speech Recognition in System Settings, or installing an on-device locale model, neither of which
// is an install of roboticus's own helper. So the mac Speech finding lives here with a grant-first
// remediation, and checkLocalSpeechBackends skips this backend.
//
// The verdict comes from the helper's no-prompt STATUS mode (voice.ProbeMacOSSpeechReadiness), the
// same probe readiness uses, so the mechanic and the status surface cannot disagree about what the
// box can do. Probing real capability rather than binary existence is the domain's requirement-6
// rule: the helper can be on PATH while the recognizer is denied or has no on-device locale model.

package mechanic

import (
	"context"
	"fmt"

	"roboticus/internal/voice"
)

// buildMacOSSpeechStatus is the seam over the real helper status probe. The real probe needs macOS,
// a helper binary, and reads a TCC grant nothing headless can produce; routing through a
// package-level var lets a test substitute a fixed status while non-test code calls the real probe,
// exactly as buildEmbedder does for the embedder tier.
var buildMacOSSpeechStatus = voice.ProbeMacOSSpeechReadiness

// macOSSpeechGrantRemediation is the operator instruction for an ungranted recognizer. Speech
// Recognition is a system permission only a logged-in user can give -- CI, automation, and the
// daemon itself cannot -- so the fix is always a manual grant in System Settings.
const macOSSpeechGrantRemediation = "grant Speech Recognition to roboticus in System Settings > Privacy & Security > Speech Recognition; " +
	"it is a system permission only a logged-in user can give, so the daemon cannot grant it for you. The first transcription " +
	"also prompts for it. Until it is granted, local voice transcription is unavailable."

// checkMacOSSpeechAuthorization reports a configured macOS Speech backend whose recognizer is not
// authorized or whose on-device locale model is unavailable. It declines (standard 3) unless voice
// is on and macos_speech is actually the selected transcriber: an enabled whisper sidecar owns
// speech-to-text regardless of stt_backend, and a cloud or whisper backend is not this check's
// concern.
func (d capabilityDomain) checkMacOSSpeechAuthorization(ctx context.Context, report *DomainReport, a *CapabilityAnalysis) {
	if d.cfg == nil || !d.cfg.Voice.Enabled {
		return
	}
	// The whisper sidecar, when enabled, IS the transcriber (voice.configureTranscriber selects it
	// unconditionally), so macos_speech is not on the path even if stt_backend still names it.
	if d.cfg.Voice.WhisperSidecarEnable {
		return
	}
	if voice.NormalizeBackend(d.cfg.Voice.STTBackend) != voice.BackendMacOSSpeech {
		return
	}
	status, err := buildMacOSSpeechStatus(ctx, voice.ConfigFromCore(*d.cfg))
	a.SpeechAuthChecked = true
	if err != nil {
		report.Proposed = append(report.Proposed, Action{
			Summary:     fmt.Sprintf("voice is configured for the macOS on-device Speech helper, but its status could not be probed: %s", err),
			Remediation: "install the helper with `roboticus upgrade` (it ships as roboticus-speech), then " + macOSSpeechGrantRemediation,
		})
		return
	}
	if !status.Authorized() {
		report.Proposed = append(report.Proposed, Action{
			Summary:     fmt.Sprintf("macOS Speech Recognition is not granted (state %q), so local voice transcription cannot run", status.Authorization),
			Remediation: macOSSpeechGrantRemediation,
		})
	}
	if !status.OnDeviceAvailable {
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("macOS on-device Speech recognition is unavailable for locale %q, so the helper refuses rather than sending audio to Apple's servers", status.Locale),
			Remediation: "install an on-device dictation language for this locale in System Settings > Keyboard > Dictation, or set voice.stt_locale to a locale whose on-device model is installed; " +
				"the helper enforces on-device recognition and will not fall back to Apple's cloud.",
		})
	}
}
