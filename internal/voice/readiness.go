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
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"roboticus/internal/llm"
)

// BackendProblem is one configured local backend that cannot run, in operator terms.
type BackendProblem struct {
	// Backend is the normalized backend name (whisper.cpp, bundled-whisper.cpp, piper).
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
// No process is spawned and no audio is touched. Resolution is local, with one exception the
// bundled-sidecar contract requires: an enabled whisper sidecar is also PROBED at its loopback
// endpoint, because that endpoint is this box's own daemon rather than a remote API, and file
// presence has already proven insufficient to tell a serving sidecar from a dead one.
//
// ctx governs that probe. It is the caller's own cancellation, not a fresh context.Background():
// a maintenance pass shutting down on Ctrl-C must be able to abort the probe rather than hold the
// pass open for the probe's own bound.
func LocalBackendProblems(ctx context.Context, cfg Config) []BackendProblem {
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
	out = append(out, whisperSidecarProblems(ctx, cfg)...)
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
	// The macOS Speech helper is NOT probed here. Its readiness is a real-capability question
	// (authorized? on-device locale model present?) answered by the helper's no-prompt status
	// mode, and that probe spawns a subprocess. There is exactly one authoritative macOS Speech
	// surface - the mechanic's checkMacOSSpeechAuthorization, which owns the grant-first
	// remediation and the WhisperSidecarEnable guard (an enabled whisper sidecar owns STT
	// regardless of stt_backend). Probing it a second time here only to discard the result cost a
	// duplicate helper spawn every maintenance pass and let this surface disagree with the
	// mechanic. A standalone consumer that needs macOS Speech readiness calls
	// ProbeMacOSSpeechReadiness directly and classifies the status it returns.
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

// WhisperSidecarNoFallbackNote is carried by every sidecar readiness problem. With the
// sidecar enabled it IS the transcriber: configureTranscriber selects it unconditionally
// and there is no fallback to the exec-per-call whisper.cpp binary or to a cloud
// backend, so an unusable sidecar means no speech-to-text at all. A reader told only
// that "whisper-server cannot run" will reasonably assume something else picked up the
// work, and a degrade nobody is told about is the failure this contract exists to
// prevent. It is one exported string so the operator surfaces that repeat it (the
// mechanic) cannot word it differently or leave it off.
const WhisperSidecarNoFallbackNote = "the enabled whisper sidecar is the ONLY speech-to-text path: nothing falls back to the exec-per-call whisper.cpp binary or to a cloud backend, so transcription fails outright until this is fixed"

// whisperReadinessProbeTimeout bounds the endpoint probe. Readiness answers for piper
// and the exec-per-call binary too, and it runs in processes with no daemon at all (the
// CLI), so a listener that accepts the connection and never replies must cost a bounded
// wait and become a reported problem rather than stalling every other backend's verdict
// behind it.
//
// It is a var, not a const: production always runs it at 2s (this is not a config knob -
// the review judged a named internal I/O bound correct here, matching preflightDialTimeout
// in internal/llm/preflight_primary.go), but a test that wants to exercise the bound itself
// needs to lower it rather than wait out the real 2s or fake a listener that outlives it.
var whisperReadinessProbeTimeout = 2 * time.Second

// whisperSidecarProblems reports why an ENABLED bundled sidecar could not transcribe on
// this box, from the same paths the daemon provisions and launches (llm owns that
// layout so there is one copy of it, not one per package) and then from the endpoint
// itself.
//
// Paths first, endpoint second, and the endpoint only when the paths are clean: a box
// with no whisper-server binary has nothing that could be serving, so probing would add
// a second way of saying the same thing.
func whisperSidecarProblems(ctx context.Context, cfg Config) []BackendProblem {
	if !cfg.WhisperSidecarEnable {
		return nil
	}
	if !cfg.WhisperSidecarSpec.IsConfigured() {
		return []BackendProblem{sidecarProblem("voice.whisper_sidecar_enable",
			"the whisper sidecar is enabled but its pinned spec is incomplete, so nothing can be provisioned or verified")}
	}
	var out []BackendProblem
	if _, err := os.Stat(llm.WhisperSidecarBinaryPath(cfg.RuntimeDir)); err != nil {
		out = append(out, sidecarProblem("voice.whisper_sidecar_enable", err.Error()))
	}
	// The model is a separate artifact from the executable, exactly as on the
	// exec-per-call path: a provisioned binary with no weights beside it is installed
	// and unusable.
	if _, err := os.Stat(llm.WhisperSidecarModelPath(cfg.RuntimeDir, cfg.WhisperSidecarSpec.File)); err != nil {
		out = append(out, sidecarProblem("voice.whisper_sidecar_file", err.Error()))
	}
	if len(out) > 0 {
		return out
	}
	if problem, ok := whisperSidecarEndpointProblem(ctx, cfg); ok {
		out = append(out, problem)
	}
	return out
}

// whisperSidecarEndpointProblem asks the endpoint whether it is serving, and whether
// what it attests is the artifact the config pins.
//
// This is the difference between readiness and a config reader. Both artifacts can be
// on disk while the daemon is not running, or while a stock whisper-server holds the
// port, or while the daemon serves an artifact the operator has since re-pinned - and
// in every one of those cases the transcriber refuses at the moment of use. Reporting
// the box healthy from file presence alone is an affirmative green produced entirely
// from facts that were true while speech-to-text was dead.
//
// The verdict comes from probeWhisperAttestation, the same check the transcriber runs,
// so readiness cannot pass a box the runtime would refuse. An endpoint that does not
// answer is a REPORTED problem, never an error returned upward: readiness answers for
// every other configured backend too, and a dead whisper endpoint must not take their
// verdicts down with it.
//
// ctx is the caller's own: whisperReadinessProbeTimeout is a ceiling ON TOP of it (via
// context.WithTimeout), so a caller with no deadline still gets bounded and a caller
// that has already cancelled aborts immediately, instead of waiting out the ceiling.
//
// The probe itself runs in a goroutine raced against a hard outer bound of 3x the
// ceiling. That outer bound is not the normal path - the ceiling above is - it exists
// so that if the ceiling or the probe's own HTTP client timeout is ever broken, this
// function still returns a reported problem instead of hanging the caller forever; the
// probe goroutine may then finish late and be discarded rather than awaited.
func whisperSidecarEndpointProblem(ctx context.Context, cfg Config) (BackendProblem, bool) {
	base := strings.TrimSpace(cfg.WhisperSidecarBaseURL)
	if base == "" {
		return sidecarProblem("voice.whisper_sidecar_enable",
			"the whisper sidecar is enabled but its endpoint address is unset, so there is nothing to transcribe against"), true
	}
	probeCtx, cancel := context.WithTimeout(ctx, whisperReadinessProbeTimeout)
	defer cancel()
	client := &http.Client{Timeout: whisperReadinessProbeTimeout}

	done := make(chan error, 1)
	go func() {
		_, err := probeWhisperAttestation(probeCtx, client, base, cfg.WhisperSidecarSpec.ModelName, cfg.WhisperSidecarSpec.SHA256)
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			return sidecarProblem("voice.whisper_sidecar_enable",
				fmt.Sprintf("the whisper sidecar endpoint at %s is not serving the pinned artifact: %v", base, err)), true
		}
		return BackendProblem{}, false
	case <-time.After(3 * whisperReadinessProbeTimeout):
		return sidecarProblem("voice.whisper_sidecar_enable",
			fmt.Sprintf("the whisper sidecar endpoint at %s did not answer within the probe bound", base)), true
	}
}

// sidecarProblem builds one sidecar readiness problem with the no-fallback statement
// attached, so no branch can report an unusable sidecar without saying that nothing
// takes over from it.
func sidecarProblem(configKey, detail string) BackendProblem {
	return BackendProblem{
		Backend:   BackendBundledWhisper,
		Role:      roleSTT,
		ConfigKey: configKey,
		Detail:    detail + "; " + WhisperSidecarNoFallbackNote,
	}
}

// openAIKeyProvider is the provider name whose keystore entry authenticates the OpenAI backend.
const openAIKeyProvider = "openai"

// openAIRoles reports which speech roles this config sends to the OpenAI backend. An enabled
// whisper sidecar owns speech-to-text whatever stt_backend says (see configureTranscriber).
func (c Config) openAIRoles() (stt, tts bool) {
	stt = !c.WhisperSidecarEnable && NormalizeBackend(c.STTBackend) == BackendOpenAI
	tts = NormalizeBackend(c.TTSBackend) == BackendOpenAI
	return stt, tts
}

// CloudKeyProblems reports each speech role sent to the OpenAI backend with no key. Whether the
// keystore holds a key is a local fact, so it is answered here; whether the service accepts it is
// a network question and is not asked.
func CloudKeyProblems(cfg Config) []BackendProblem {
	if !cfg.Enabled || cfg.APIKey != "" {
		return nil
	}
	stt, tts := cfg.openAIRoles()
	detail := fmt.Sprintf("no %s_api_key in the keystore, so every request fails with HTTP 401", openAIKeyProvider)
	var out []BackendProblem
	if stt {
		out = append(out, BackendProblem{Backend: BackendOpenAI, Role: roleSTT, ConfigKey: "voice.stt_backend", Detail: detail})
	}
	if tts {
		out = append(out, BackendProblem{Backend: BackendOpenAI, Role: roleTTS, ConfigKey: "voice.tts_backend", Detail: detail})
	}
	return out
}
