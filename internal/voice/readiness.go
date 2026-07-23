// readiness.go — can the configured LOCAL speech backends actually run on this box?
//
// The answer must come from the SAME resolvers the runtime uses. A second copy of "where does
// whisper live" disagrees the moment either side changes: the first version of the mechanic's
// check looked for `whisper-cli` only, while ResolveWhisperCPPExecutable also accepts `whisper`,
// and it did not know about piper's packaged runtime path at all -- both of which would have
// reported a perfectly working box as broken. Resolution stays here, where the runtime already
// does it, and callers ask a question rather than reimplementing the answer.

package voice

import (
	"os"

	"roboticus/internal/llm"
)

// BackendProblem is one configured local backend that cannot run, in operator terms.
type BackendProblem struct {
	// Backend is the normalized backend name (whisper.cpp, whisper-server, piper).
	Backend string
	// Role is "speech-to-text" or "text-to-speech".
	Role string
	// ConfigKey names the setting that fixes it, or "" when the problem is a missing install
	// rather than a missing setting.
	ConfigKey string
	// Detail is the resolver's own error text: the exact reason the runtime would fail with.
	Detail string
}

const (
	roleSTT = "speech-to-text"
	roleTTS = "text-to-speech"
)

// LocalBackendProblems reports why each configured LOCAL speech backend could not start, using the
// runtime's own resolution. It returns nothing for a cloud backend: whether a remote API answers is
// a network question this cannot settle from local state, and guessing is worse than declining.
//
// It resolves paths only -- no process is spawned and no audio is touched.
func LocalBackendProblems(cfg Config) []BackendProblem {
	if !cfg.Enabled {
		return nil
	}
	var out []BackendProblem
	// With the bundled sidecar enabled, the operator-supplied whisper.cpp binary and
	// model are no longer on the transcription path (see configureTranscriber), so
	// reporting them missing would flag a perfectly working box as broken - the exact
	// failure this file's header describes. Suppressing them with nothing in their
	// place is the OTHER half of that failure, and worse: an enabled sidecar whose
	// artifacts are absent cannot transcribe at all, and reporting no problem would be
	// an affirmative green on a box with no speech-to-text. So the sidecar's own
	// artifacts are checked here instead.
	out = append(out, whisperSidecarProblems(cfg)...)
	if !cfg.WhisperSidecarEnable && NormalizeBackend(cfg.STTBackend) == BackendWhisperCPP {
		if _, err := ResolveWhisperCPPExecutable(cfg.WhisperPath); err != nil {
			out = append(out, BackendProblem{
				Backend: BackendWhisperCPP, Role: roleSTT,
				ConfigKey: "voice.whisper_path", Detail: err.Error(),
			})
		}
		// The model is a separate artifact from the executable: whisper.cpp with no model is
		// installed but unusable, and the runtime fails on exactly this check.
		if _, err := resolveWhisperModel(cfg.WhisperModelPath); err != nil {
			out = append(out, BackendProblem{
				Backend: BackendWhisperCPP, Role: roleSTT,
				ConfigKey: "voice.whisper_model_path", Detail: err.Error(),
			})
		}
	}
	if NormalizeBackend(cfg.TTSBackend) == BackendPiper {
		runtimeDir := piperRuntimeDir(cfg.RuntimeDir)
		if _, err := resolvePiperExecutable(cfg.TTSPath, runtimeDir); err != nil {
			out = append(out, BackendProblem{
				Backend: BackendPiper, Role: roleTTS,
				ConfigKey: "voice.tts_path", Detail: err.Error(),
			})
		}
		if _, _, err := resolvePiperModel(cfg.TTSModel, runtimeDir, cfg.TTSVoice); err != nil {
			out = append(out, BackendProblem{
				Backend: BackendPiper, Role: roleTTS,
				ConfigKey: "voice.tts_model", Detail: err.Error(),
			})
		}
	}
	return out
}

// whisperSidecarProblems reports why an ENABLED bundled sidecar could not transcribe on
// this box, from the same paths the daemon provisions and launches (llm owns that
// layout so there is one copy of it, not one per package).
//
// What it can answer is what it answers: the pin is complete, whisper-server is on
// disk, and the pinned model file is on disk. Whether the daemon has the endpoint bound
// and the child serving is a running-process fact this path-only check cannot settle -
// that is WhisperSidecarState on the readiness surface - and guessing at it here would
// be the guess this package declines to make.
func whisperSidecarProblems(cfg Config) []BackendProblem {
	if !cfg.WhisperSidecarEnable {
		return nil
	}
	if !cfg.WhisperSidecarSpec.IsConfigured() {
		return []BackendProblem{{
			Backend: BackendWhisperServer, Role: roleSTT,
			ConfigKey: "voice.whisper_sidecar_enable",
			Detail:    "the whisper sidecar is enabled but its pinned spec is incomplete, so nothing can be provisioned or verified",
		}}
	}
	var out []BackendProblem
	if _, err := os.Stat(llm.WhisperSidecarBinaryPath(cfg.RuntimeDir)); err != nil {
		out = append(out, BackendProblem{
			Backend: BackendWhisperServer, Role: roleSTT,
			ConfigKey: "voice.whisper_sidecar_enable",
			Detail:    err.Error(),
		})
	}
	// The model is a separate artifact from the executable, exactly as on the
	// exec-per-call path: a provisioned binary with no weights beside it is installed
	// and unusable.
	if _, err := os.Stat(llm.WhisperSidecarModelPath(cfg.RuntimeDir, cfg.WhisperSidecarSpec.File)); err != nil {
		out = append(out, BackendProblem{
			Backend: BackendWhisperServer, Role: roleSTT,
			ConfigKey: "voice.whisper_sidecar_file",
			Detail:    err.Error(),
		})
	}
	return out
}
