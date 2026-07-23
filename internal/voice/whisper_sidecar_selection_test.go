package voice

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// sidecarSelectionConfig is one config differing ONLY in whisper_sidecar_enable, so a
// behavior difference between the two can be attributed to the flag and nothing else.
// WhisperPath points at a path that does not exist so the exec-per-call whisper.cpp
// path fails deterministically on any box, installed whisper.cpp or not.
func sidecarSelectionConfig(t *testing.T, enable bool) core.Config {
	t.Helper()
	var cfg core.Config
	cfg.Voice.Enabled = true
	cfg.Voice.STTBackend = BackendWhisperCPP
	cfg.Voice.WhisperPath = filepath.Join(t.TempDir(), "no-such-whisper-cli")
	cfg.Voice.WhisperSidecarEnable = enable
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "b1c4a2e5"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	return cfg
}

// TestWhisperSidecarEnableSelectsTheSidecarTranscriber is the consumer proof for the
// [voice].whisper_sidecar_* config surface: before this, nothing read the flag, so
// docs/CONFIG.md (shipped inside the product-knowledge pack) advertised a knob that
// changed nothing. The flag must select the daemon-owned sidecar transcriber over the
// exec-per-call whisper.cpp binary, which is what makes the sidecar a REAL backend and
// not a second install the operator has to perform.
func TestWhisperSidecarEnableSelectsTheSidecarTranscriber(t *testing.T) {
	svc, err := NewTranscriptionService(ConfigFromCore(sidecarSelectionConfig(t, true)))
	if err != nil {
		t.Fatalf("enabling the whisper sidecar must not require an operator-installed whisper.cpp: %v", err)
	}
	ws, ok := svc.transcriber.(*WhisperServerTranscriber)
	if !ok {
		t.Fatalf("transcriber = %T, want *WhisperServerTranscriber (the sidecar-backed one)", svc.transcriber)
	}
	if ws.modelName != "whisper-base.en" {
		t.Errorf("transcriber model = %q, want the config-pinned whisper-base.en; the model-mismatch guard is keyed on it", ws.modelName)
	}
	if ws.artifactSHA256 != "b1c4a2e5" {
		t.Errorf("transcriber artifact pin = %q, want the config-pinned SHA256; the attestation check is keyed on it", ws.artifactSHA256)
	}
	if ws.baseURL != llm.WhisperSidecarBaseURL() {
		t.Errorf("transcriber baseURL = %q, want the daemon-owned attest endpoint %q", ws.baseURL, llm.WhisperSidecarBaseURL())
	}
}

// TestWhisperSidecarWithoutArtifactPinFailsLoud: the endpoint's attested digest is
// compared against this pin, and it is the ONLY check that can tell the daemon-owned
// endpoint from anything else holding the port. An empty pin would leave a transcriber
// that will send audio to a listener it cannot identify.
func TestWhisperSidecarWithoutArtifactPinFailsLoud(t *testing.T) {
	cfg := sidecarSelectionConfig(t, true)
	cfg.Voice.WhisperSidecarSHA256 = ""
	_, err := NewTranscriptionService(ConfigFromCore(cfg))
	if err == nil {
		t.Fatal("an enabled sidecar with no pinned artifact hash must fail loud, not build a transcriber that cannot verify the endpoint")
	}
	if !strings.Contains(err.Error(), "whisper_sidecar_sha256") {
		t.Errorf("error %q must name the config key that fixes it", err)
	}
}

// TestWhisperSidecarDisabledKeepsExecPerCallWhisper is the other half of the same
// proof: with the flag off the identical config still resolves the operator-supplied
// whisper.cpp binary (and fails here because that binary is absent). Without this the
// test above could pass on a change that ALWAYS used the sidecar, which would be a
// silent behavior change for every existing whisper.cpp install.
func TestWhisperSidecarDisabledKeepsExecPerCallWhisper(t *testing.T) {
	_, err := NewTranscriptionService(ConfigFromCore(sidecarSelectionConfig(t, false)))
	if err == nil {
		t.Fatal("with the sidecar disabled the exec-per-call whisper.cpp resolver must still run (and fail on the missing binary)")
	}
	if !strings.Contains(err.Error(), "no-such-whisper-cli") {
		t.Errorf("error %q does not name the configured whisper.cpp executable; the disabled path did not run the exec resolver", err)
	}
}

// TestWhisperSidecarWithoutModelNameFailsLoud: the transcriber's model-mismatch guard
// compares the endpoint's reported model against the config-pinned name, so an empty
// pinned name would disable the guard silently - it would accept whatever model the
// endpoint claims. Config validation already rejects this combination; the runtime
// refuses it too rather than building a transcriber that cannot detect a mismatch.
func TestWhisperSidecarWithoutModelNameFailsLoud(t *testing.T) {
	cfg := sidecarSelectionConfig(t, true)
	cfg.Voice.WhisperSidecarModelName = ""
	_, err := NewTranscriptionService(ConfigFromCore(cfg))
	if err == nil {
		t.Fatal("an enabled sidecar with no pinned model name must fail loud, not build an unguarded transcriber")
	}
}

// TestWhisperSidecarSuppressesExecWhisperReadinessProblems: LocalBackendProblems is
// what the mechanic reports as "your box cannot transcribe". With the sidecar enabled
// the exec-per-call binary and model are no longer on the transcription path, so
// reporting them missing would flag a working box as broken.
//
// Suppressing them and reporting nothing at all is the opposite lie, and the one this
// test now also pins: an enabled sidecar whose whisper-server and model are absent
// cannot transcribe anything, so it must produce its OWN problems rather than an
// affirmative green.
func TestWhisperSidecarSuppressesExecWhisperReadinessProblems(t *testing.T) {
	cfg := sidecarSelectionConfig(t, false)
	if got := LocalBackendProblems(ConfigFromCore(cfg)); len(got) == 0 {
		t.Fatal("a missing whisper.cpp binary must be reported while the exec-per-call path is the transcriber")
	}
	cfg.Voice.WhisperSidecarEnable = true
	problems := LocalBackendProblems(ConfigFromCore(cfg))
	for _, p := range problems {
		if p.Backend == BackendWhisperCPP {
			t.Errorf("sidecar enabled but readiness still reports the unused exec-per-call path: %+v", p)
		}
	}
	sidecarProblems := 0
	for _, p := range problems {
		if p.Backend == BackendWhisperServer {
			sidecarProblems++
		}
	}
	if sidecarProblems == 0 {
		t.Fatal("the sidecar is enabled and neither whisper-server nor its model is on this box, yet readiness reports no problem: that is an affirmative green on a box that cannot transcribe")
	}
}

// TestWhisperSidecarProvisionedReportsNoProblem is the other half: with both artifacts
// present, readiness must stay silent. Without it the check above would pass on a
// change that reported a problem unconditionally, which would flag every working
// sidecar box as broken - the exact failure readiness.go's header describes.
func TestWhisperSidecarProvisionedReportsNoProblem(t *testing.T) {
	cfg := sidecarSelectionConfig(t, true)
	instanceDir := t.TempDir()
	// core.InstanceDir derives the runtime home from the database path, the same way the
	// daemon does when it provisions these artifacts.
	cfg.Database.Path = filepath.Join(instanceDir, "state.db")
	writeFakeFile(t, llm.WhisperSidecarBinaryPath(instanceDir))
	writeFakeFile(t, llm.WhisperSidecarModelPath(instanceDir, cfg.Voice.WhisperSidecarFile))

	vcfg := ConfigFromCore(cfg)
	if vcfg.RuntimeDir != instanceDir {
		t.Fatalf("RuntimeDir = %q, want the instance dir %q the daemon provisions into", vcfg.RuntimeDir, instanceDir)
	}
	for _, p := range LocalBackendProblems(vcfg) {
		if p.Backend == BackendWhisperServer {
			t.Errorf("a fully provisioned sidecar was reported broken: %+v", p)
		}
	}
}

// writeFakeFile creates an empty file (and its parents) so a presence check finds it.
func writeFakeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
}
