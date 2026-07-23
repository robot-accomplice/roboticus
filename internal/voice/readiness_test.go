package voice

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// deadWhisperEndpoint is a loopback address nothing can be listening on: port 1 is
// privileged, so a dial there is refused immediately on every supported platform.
// Using a closed httptest port instead would race another process onto it.
const deadWhisperEndpoint = "http://127.0.0.1:1"

// provisionedSidecarConfig is an enabled sidecar whose binary and model ARE on disk,
// so the path-only half of readiness is satisfied and any remaining problem can only
// have come from probing the endpoint.
func provisionedSidecarConfig(t *testing.T) (core.Config, string) {
	t.Helper()
	cfg := sidecarSelectionConfig(t, true)
	instanceDir := t.TempDir()
	// core.InstanceDir derives the runtime home from the database path, the same way
	// the daemon does when it provisions these artifacts.
	cfg.Database.Path = filepath.Join(instanceDir, "state.db")
	writeFakeFile(t, llm.WhisperSidecarBinaryPath(instanceDir))
	writeFakeFile(t, llm.WhisperSidecarModelPath(instanceDir, cfg.Voice.WhisperSidecarFile))
	return cfg, instanceDir
}

// sidecarReadinessAt runs readiness against a provisioned sidecar pointed at baseURL
// and returns only the whisper-server problems, which are the ones under test.
func sidecarReadinessAt(t *testing.T, baseURL string) []BackendProblem {
	t.Helper()
	cfg, _ := provisionedSidecarConfig(t)
	vcfg := ConfigFromCore(cfg)
	vcfg.WhisperSidecarBaseURL = baseURL
	var out []BackendProblem
	for _, p := range LocalBackendProblems(vcfg) {
		if p.Backend == BackendWhisperServer {
			out = append(out, p)
		}
	}
	return out
}

// TestWhisperSidecarReadiness_ReportsAnUnreachableEndpoint is requirement 6: readiness
// must PROBE REALITY, not read config and stat files. A box whose whisper-server binary
// and model are both provisioned but whose daemon is not serving the endpoint cannot
// transcribe a single clip, and the path-only check reported it clean - an affirmative
// green produced entirely from facts that were true while speech-to-text was dead.
func TestWhisperSidecarReadiness_ReportsAnUnreachableEndpoint(t *testing.T) {
	problems := sidecarReadinessAt(t, deadWhisperEndpoint)
	if len(problems) == 0 {
		t.Fatal("both sidecar artifacts are on disk but nothing is serving the endpoint, yet readiness reports the box able to transcribe")
	}
	if !strings.Contains(problems[0].Detail, deadWhisperEndpoint) && !strings.Contains(problems[0].Detail, "127.0.0.1:1") {
		t.Errorf("the problem must name the endpoint that did not answer so the operator knows what to start; got %q", problems[0].Detail)
	}
}

// TestWhisperSidecarReadiness_ReportsAnEndpointServingADifferentArtifact is the other
// half of "probe reality": a listener that IS up but attests a digest other than the
// pinned one is serving a different model file. The transcriber already refuses it at
// the moment of use, so readiness that calls the box healthy is promising a capability
// the runtime will decline.
func TestWhisperSidecarReadiness_ReportsAnEndpointServingADifferentArtifact(t *testing.T) {
	server := newWhisperServerStub(t, "whisper-base.en", testWhisperServerOtherDigest, nil)
	defer server.Close()

	problems := sidecarReadinessAt(t, server.URL)
	if len(problems) == 0 {
		t.Fatal("the endpoint attests an artifact the config does not pin, yet readiness reports no problem")
	}
	if !strings.Contains(problems[0].Detail, testWhisperServerOtherDigest) {
		t.Errorf("the problem must name the digest actually served so the mismatch is diagnosable; got %q", problems[0].Detail)
	}
}

// TestWhisperSidecarReadiness_ReportsAnEndpointThatAttestsNothing: a stock
// whisper-server (or any unrelated listener) holding the port answers /health with a
// bare status and no attestation. The transcriber refuses to send it audio, so
// readiness must report it rather than treating "something answered" as healthy.
func TestWhisperSidecarReadiness_ReportsAnEndpointThatAttestsNothing(t *testing.T) {
	server := newWhisperServerStub(t, "", "", nil)
	defer server.Close()

	if problems := sidecarReadinessAt(t, server.URL); len(problems) == 0 {
		t.Fatal("a listener that attests no artifact gets no audio from the transcriber, yet readiness reports the box healthy")
	}
}

// TestWhisperSidecarReadiness_ServingThePinnedArtifactIsClean is the counterweight:
// without it every check above would pass on a change that reported a problem
// unconditionally, which would flag every working sidecar box as broken - the exact
// failure readiness.go's header describes. It also pins the RuntimeDir wiring, because
// a readiness check that looked in the wrong directory would report every box broken
// for a reason that has nothing to do with the sidecar.
func TestWhisperSidecarReadiness_ServingThePinnedArtifactIsClean(t *testing.T) {
	cfg, instanceDir := provisionedSidecarConfig(t)
	server := newWhisperServerStub(t, cfg.Voice.WhisperSidecarModelName, cfg.Voice.WhisperSidecarSHA256, nil)
	defer server.Close()

	vcfg := ConfigFromCore(cfg)
	if vcfg.RuntimeDir != instanceDir {
		t.Fatalf("RuntimeDir = %q, want the instance dir %q the daemon provisions into", vcfg.RuntimeDir, instanceDir)
	}
	vcfg.WhisperSidecarBaseURL = server.URL
	for _, p := range LocalBackendProblems(vcfg) {
		if p.Backend == BackendWhisperServer {
			t.Errorf("a provisioned sidecar serving the pinned artifact was reported broken: %+v", p)
		}
	}
}

// TestWhisperSidecarReadiness_EveryProblemSaysNothingFallsBack is the loud-fallback
// rule. With the sidecar enabled, configureTranscriber does NOT fall back to the
// exec-per-call whisper.cpp binary or to a cloud backend - it builds the sidecar
// transcriber and that transcriber refuses. An operator reading "whisper-server cannot
// run" with no more than that will reasonably assume something else picked up the work,
// which is the silent degrade this contract exists to prevent.
func TestWhisperSidecarReadiness_EveryProblemSaysNothingFallsBack(t *testing.T) {
	cases := map[string][]BackendProblem{
		"endpoint unreachable": sidecarReadinessAt(t, deadWhisperEndpoint),
		"artifacts absent":     sidecarProblemsOf(LocalBackendProblems(ConfigFromCore(sidecarSelectionConfig(t, true)))),
		"spec incomplete":      sidecarProblemsOf(LocalBackendProblems(ConfigFromCore(incompleteSidecarConfig(t)))),
	}
	for name, problems := range cases {
		if len(problems) == 0 {
			t.Fatalf("%s: expected at least one sidecar problem to inspect", name)
		}
		for _, p := range problems {
			if !strings.Contains(p.Detail, WhisperSidecarNoFallbackNote) {
				t.Errorf("%s: problem %q does not state that nothing falls back; a reader will assume another backend covered it", name, p.Detail)
			}
		}
	}
}

// TestWhisperSidecarReadiness_ProbeIsBounded: readiness runs in processes with no
// daemon at all (the CLI's status and doctor paths), and it answers for piper and the
// exec-per-call binary too. A listener that accepts the connection and never answers
// must cost a bounded wait and become a REPORTED problem, not stall every other
// backend's verdict behind it.
func TestWhisperSidecarReadiness_ProbeIsBounded(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-release
	}))
	defer server.Close()
	defer close(release)

	start := time.Now()
	problems := sidecarReadinessAt(t, server.URL)
	elapsed := time.Since(start)

	if len(problems) == 0 {
		t.Fatal("an endpoint that never answers must be reported as a problem, not treated as healthy")
	}
	if limit := 3 * whisperReadinessProbeTimeout; elapsed > limit {
		t.Errorf("readiness took %s against a hanging endpoint, want under %s: a CLI probe must not stall on a stuck listener", elapsed, limit)
	}
}

// TestWhisperSidecarUnusableRefusesRatherThanDegrading pins what the runtime actually
// does when the sidecar is enabled and cannot be used: it REFUSES. There is no fallback
// to the exec-per-call whisper.cpp binary and none to a cloud backend, and there must
// not be one - a silent switch to a different engine would change what produced a
// transcript without telling anyone. This test fails if someone ever adds one, at which
// point the fallback has to be made loud rather than left implicit.
func TestWhisperSidecarUnusableRefusesRatherThanDegrading(t *testing.T) {
	vcfg := ConfigFromCore(sidecarSelectionConfig(t, true))
	vcfg.WhisperSidecarBaseURL = deadWhisperEndpoint
	svc, err := NewTranscriptionService(vcfg)
	if err != nil {
		t.Fatalf("NewTranscriptionService: %v", err)
	}
	if _, isExec := svc.transcriber.(*WhisperCPPTranscriber); isExec {
		t.Fatal("the enabled sidecar silently degraded to the exec-per-call whisper.cpp transcriber")
	}
	if _, isCloud := svc.transcriber.(*OpenAIAdapter); isCloud {
		t.Fatal("the enabled sidecar silently degraded to the cloud transcriber; audio would leave the box unannounced")
	}
	_, err = svc.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if err == nil {
		t.Fatal("an enabled sidecar with no endpoint must fail the transcription, not produce a transcript from somewhere else")
	}
}

// incompleteSidecarConfig enables the sidecar with a spec that cannot identify any
// artifact, which is the branch readiness answers before it looks at disk.
func incompleteSidecarConfig(t *testing.T) core.Config {
	t.Helper()
	cfg := sidecarSelectionConfig(t, true)
	cfg.Voice.WhisperSidecarFile = ""
	return cfg
}

// sidecarProblemsOf keeps only the whisper-server problems from a readiness verdict.
func sidecarProblemsOf(problems []BackendProblem) []BackendProblem {
	var out []BackendProblem
	for _, p := range problems {
		if p.Backend == BackendWhisperServer {
			out = append(out, p)
		}
	}
	return out
}
