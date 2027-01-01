package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/voice"
)

// macOSSpeechPermissionPromptStateKey is the runtime_settings key recording that the pre-
// authorization notice has been shown. Once set, the notice does not repeat: it warns the operator
// that a system prompt is coming, and nagging every restart while they decide would be noise. Both
// this key and the event topic below derive the backend name from core.MacOSSpeechBackendName rather
// than restating it, so the bundled-sidecar contract's one-name rule (the string is declared once)
// holds even for these compound identifiers.
const macOSSpeechPermissionPromptStateKey = core.MacOSSpeechBackendName + "_permission_prompt_shown"

// macOSSpeechPermissionEvent is the event-bus topic the one-time notice is published on.
const macOSSpeechPermissionEvent = "config." + core.MacOSSpeechBackendName + "_permission"

// macOSSpeechSelected reports whether the macOS on-device Speech helper is the transcriber that
// would actually run: voice on, no whisper sidecar (which owns speech-to-text when enabled), and
// stt_backend resolving to macos_speech. Only then is a coming Speech Recognition prompt relevant.
func macOSSpeechSelected(cfg *core.Config) bool {
	if cfg == nil || !cfg.Voice.Enabled || cfg.Voice.WhisperSidecarEnable {
		return false
	}
	return voice.NormalizeBackend(cfg.Voice.STTBackend) == voice.BackendMacOSSpeech
}

// shouldWarnMacOSSpeechPermission decides whether to surface the pre-authorization notice. It fires
// only when the mac Speech helper is the selected transcriber AND the recognizer has not been
// asked yet (not_determined) AND the notice has not already been shown. An already-granted (or
// denied/restricted) recognizer has nothing pending to warn about; a second boot must stay silent.
// Pure for testability.
func shouldWarnMacOSSpeechPermission(selected bool, authorization string, alreadyWarned bool) bool {
	if !selected || alreadyWarned {
		return false
	}
	return authorization == voice.MacOSSpeechNotDetermined
}

// maybeWarnMacOSSpeechPermission warns the operator, before any transcription triggers it, that
// macOS will show a one-time Speech Recognition prompt on first use. It probes the helper's
// no-prompt status mode (so it never triggers the dialog itself) and publishes the notice once via
// the same operator-notice surface the embedder-upgrade prompt uses. Best-effort and non-fatal: a
// persistence error only risks repeating the notice, never blocks startup. A missing or unprobeable
// helper is left to readiness and the mechanic to report; this is only the permission heads-up.
func (d *Daemon) maybeWarnMacOSSpeechPermission(ctx context.Context) {
	if d == nil || d.store == nil || d.cfg == nil {
		return
	}
	if !macOSSpeechSelected(d.cfg) {
		return
	}
	status, err := voice.ProbeMacOSSpeechReadiness(ctx, voice.ConfigFromCore(*d.cfg))
	if err != nil {
		return
	}
	rq := db.NewRouteQueries(d.store)
	var shown string
	_ = rq.GetRuntimeSetting(ctx, macOSSpeechPermissionPromptStateKey).Scan(&shown)
	if !shouldWarnMacOSSpeechPermission(true, status.Authorization, shown != "") {
		return
	}
	log.Warn().Msg(macOSSpeechPermissionOperatorText())
	if d.eventBus != nil {
		d.eventBus.PublishEvent(macOSSpeechPermissionEvent, map[string]any{
			"origin":        "runtime",
			"operator_text": macOSSpeechPermissionOperatorText(),
		})
		d.eventBus.NotifyTopicChanged(api.TopicConfig)
	}
	if err := rq.UpsertRuntimeSetting(ctx, macOSSpeechPermissionPromptStateKey, "shown"); err != nil {
		log.Warn().Err(err).Msg("could not persist macOS Speech permission notice state; it may repeat next start")
	}
}

// macOSSpeechPermissionOperatorText is the operator-facing copy. It explains, in plain language,
// that macOS will ask for permission on first use, why (voice notes are transcribed privately on
// this computer), and what declining costs, so the prompt is expected rather than a surprise.
func macOSSpeechPermissionOperatorText() string {
	return "🎙️ Roboticus is set up to transcribe voice notes privately on this Mac, using Apple's on-device " +
		"speech recognition. The first time it does, macOS will ask you once to allow Speech Recognition. " +
		"That prompt is expected. If you allow it, voice transcription stays entirely on your computer with " +
		"nothing sent to any outside service. If you decline, local voice transcription will be unavailable " +
		"until you allow it in System Settings, Privacy and Security, Speech Recognition."
}
