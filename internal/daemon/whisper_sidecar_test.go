package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/proc"
	"roboticus/internal/voice"
)

// whisperHelperEnv names the env var that turns this test binary into a stand-in for
// whisper-server. The daemon spawns a small shell script (see fakeWhisperServer) that
// re-execs the test binary in this mode, the standard os/exec helper-process pattern
// already used in internal/proc: it gives the lifecycle tests a REAL supervised child
// process that really serves /inference, without needing whisper.cpp on the box.
const whisperHelperEnv = "GO_WHISPER_SERVER_HELPER_PORT"

// whisperHelperTranscript is what the stand-in whisper-server returns, so a transcript
// arriving at the caller proves the bytes actually traversed the daemon's endpoint into
// the supervised child and back.
const whisperHelperTranscript = "the sidecar transcribed this"

// TestWhisperServerHelperProcess is not a real test: it is the stand-in whisper-server
// re-exec'd as the supervised child. It serves whisper.cpp's /inference contract on the
// upstream port and stays up until the supervisor kills it.
func TestWhisperServerHelperProcess(t *testing.T) {
	port := os.Getenv(whisperHelperEnv)
	if port == "" {
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/inference", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"text": whisperHelperTranscript, "language": "en", "duration": 1.5})
	})
	srv := &http.Server{Addr: net.JoinHostPort("127.0.0.1", port), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	_ = srv.ListenAndServe()
}

// fakeWhisperServer writes an executable stand-in for whisper-server at binPath. It
// records the exact argv the daemon launched it with (so the test can prove the pinned
// model file and port were passed) and then becomes the helper HTTP server above.
func fakeWhisperServer(t *testing.T, binPath, argsPath string, upstreamPort int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" > %q\n%s=%d exec %q -test.run=^TestWhisperServerHelperProcess$\n",
		argsPath, whisperHelperEnv, upstreamPort, self)
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// freePort reserves a loopback port and releases it, so the two whisper ports under
// test cannot collide with a running production daemon's 11437/11438.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// whisperTestConfig builds a config whose instance dir is dir, with the whisper sidecar
// enabled and pinned to a model file the test writes itself (content hash and all), so
// provisioning verifies a REAL file and never reaches the network.
func whisperTestConfig(t *testing.T, dir string, enable bool) *core.Config {
	t.Helper()
	c := &core.Config{}
	c.Database.Path = filepath.Join(dir, "state.db")
	c.Voice.Enabled = true
	c.Voice.STTBackend = voice.BackendWhisperCPP
	c.Voice.WhisperSidecarEnable = enable
	c.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	c.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	c.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	c.Voice.WhisperSidecarModelName = "whisper-base.en"
	return c
}

// writePinnedWhisperModel places the pinned model where the daemon provisions it and
// pins the config to that file's real SHA256. ProvisionGGUF then verifies the hash and
// returns "already provisioned" - the idempotent path, exercised offline.
func writePinnedWhisperModel(t *testing.T, cfg *core.Config) {
	t.Helper()
	content := []byte("ggml whisper weights (test)")
	sum := sha256.Sum256(content)
	cfg.Voice.WhisperSidecarSHA256 = hex.EncodeToString(sum[:])
	path := whisperSidecarModelPath(cfg, cfg.Voice.WhisperSidecarSpec())
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

// pollUntil polls cond until it holds or the deadline passes. Process lifecycle is
// asynchronous, and a fixed wait on it is the repo's #1 source of flaky tests: poll
// the observable condition instead.
func pollUntil(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		case <-tick.C:
		}
	}
}

// TestWhisperSidecar_TranscribesThroughTheDaemonOwnedEndpoint is behavior 1: sidecar
// enabled, artifacts provisioned, a reachable server -> the transcriber the daemon
// exposes IS the sidecar-backed one, end to end through the real supervised process.
//
// It also pins the thing this task exists to prevent: stock whisper-server reports
// nothing about what it loaded, so a transcriber pointed at it would have nothing to
// verify. The daemon therefore OWNS the endpoint the transcriber talks to and attests
// the model it launched plus the digest it measured off that model file - asserted here
// in all three directions (a matching pin transcribes, a mismatched model name refuses,
// a mismatched artifact digest refuses).
func TestWhisperSidecar_TranscribesThroughTheDaemonOwnedEndpoint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in whisper-server is a /bin/sh script")
	}
	dir := t.TempDir()
	cfg := whisperTestConfig(t, dir, true)
	writePinnedWhisperModel(t, cfg)

	attestPort, upstreamPort := freePort(t), freePort(t)
	t.Setenv(llm.EnvWhisperSidecarPort, strconv.Itoa(attestPort))
	t.Setenv(llm.EnvWhisperUpstreamPort, strconv.Itoa(upstreamPort))
	argsPath := filepath.Join(dir, "whisper-server.argv")
	fakeWhisperServer(t, whisperSidecarBinaryPath(cfg), argsPath, upstreamPort)

	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemon{cfg: cfg}
	d.startWhisperSidecar(ctx)
	t.Cleanup(func() {
		cancel()
		waitWithTimeout(t, &d.wg)
	})

	baseURL := llm.SidecarBaseURL(attestPort)
	var health struct {
		Status         string `json:"status"`
		Model          string `json:"model"`
		ArtifactSHA256 string `json:"artifact_sha256"`
	}
	pollUntil(t, 20*time.Second, "the whisper sidecar to report healthy", func() bool {
		resp, err := ctxGet(t.Context(), baseURL+"/health")
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		return json.NewDecoder(resp.Body).Decode(&health) == nil
	})
	if health.Model != cfg.Voice.WhisperSidecarModelName {
		t.Fatalf("/health model = %q, want the launched model %q; without it the transcriber's mismatch guard can never fire",
			health.Model, cfg.Voice.WhisperSidecarModelName)
	}
	// The attested digest must be MEASURED off the provisioned file. writePinnedWhisperModel
	// hashed the bytes it wrote and pinned the config to that value, so the two agree here -
	// but the daemon reached its value by re-reading the artifact, which is what lets the
	// comparison fail when the file on disk is not the one the caller pinned.
	if health.ArtifactSHA256 != cfg.Voice.WhisperSidecarSHA256 {
		t.Fatalf("/health artifact_sha256 = %q, want the digest measured off the provisioned model %q",
			health.ArtifactSHA256, cfg.Voice.WhisperSidecarSHA256)
	}
	if got := d.WhisperSidecarState(); got != "healthy" {
		t.Errorf("WhisperSidecarState = %q, want healthy", got)
	}

	argv, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("the daemon never launched whisper-server: %v", err)
	}
	wantModel := whisperSidecarModelPath(cfg, cfg.Voice.WhisperSidecarSpec())
	if !strings.Contains(string(argv), wantModel) || !strings.Contains(string(argv), strconv.Itoa(upstreamPort)) {
		t.Errorf("whisper-server argv %q must name the pinned model %q and the upstream port %d", argv, wantModel, upstreamPort)
	}

	res, err := voice.NewWhisperServerTranscriber(voice.WhisperServerConfig{BaseURL: baseURL, ModelName: cfg.Voice.WhisperSidecarModelName, ArtifactSHA256: cfg.Voice.WhisperSidecarSHA256, Client: nil}).
		Transcribe(ctx, voice.TranscriptionRequest{Audio: []byte("RIFF-audio"), Format: voice.AudioWav})
	if err != nil {
		t.Fatalf("transcribe through the daemon-owned endpoint: %v", err)
	}
	if res.Text != whisperHelperTranscript {
		t.Errorf("transcript = %q, want %q from the supervised whisper-server", res.Text, whisperHelperTranscript)
	}
	if res.Backend != voice.BackendBundledWhisper || res.Model != cfg.Voice.WhisperSidecarModelName {
		t.Errorf("transcript attributed to backend %q model %q, want %q/%q", res.Backend, res.Model, voice.BackendBundledWhisper, cfg.Voice.WhisperSidecarModelName)
	}

	if _, err := voice.NewWhisperServerTranscriber(voice.WhisperServerConfig{BaseURL: baseURL, ModelName: "some-other-whisper", ArtifactSHA256: cfg.Voice.WhisperSidecarSHA256, Client: nil}).
		Transcribe(ctx, voice.TranscriptionRequest{Audio: []byte("RIFF-audio"), Format: voice.AudioWav}); err == nil {
		t.Fatal("a transcriber pinned to a different model must be refused by the attested /health, not served")
	}
	// The digest half of the same refusal, and the one that can fail for a REAL in-process
	// reason: the caller's pin is a different artifact than the bytes the daemon measured.
	otherDigest := strings.Repeat("a", len(cfg.Voice.WhisperSidecarSHA256))
	if _, err := voice.NewWhisperServerTranscriber(voice.WhisperServerConfig{BaseURL: baseURL, ModelName: cfg.Voice.WhisperSidecarModelName, ArtifactSHA256: otherDigest, Client: nil}).
		Transcribe(ctx, voice.TranscriptionRequest{Audio: []byte("RIFF-audio"), Format: voice.AudioWav}); err == nil {
		t.Fatal("a transcriber pinned to a different artifact digest must be refused by the attested /health, not served")
	}

	// Every proxied response carries exactly ONE Content-Type. The daemon sets its own on
	// the branches it answers itself; setting it before delegating gives ReverseProxy's
	// header copy something to ADD to, and every transcription comes back with two.
	proxied, err := ctxPost(t.Context(), baseURL+"/inference", "multipart/form-data; boundary=x", strings.NewReader(""))
	if err != nil {
		t.Fatalf("probe the proxied path: %v", err)
	}
	defer func() { _ = proxied.Body.Close() }()
	if got := proxied.Header.Values("Content-Type"); len(got) != 1 {
		t.Errorf("proxied response Content-Type = %v, want exactly one value", got)
	}
}

// ctxGet and ctxPost carry the test's context into the probe. The bare http.Get/http.Post
// convenience wrappers cannot, which is what noctx flags: a probe with no deadline of its own
// outlives the test that started it. Suppressing the linter here would have accepted exactly the
// hang these probes are meant to detect.
func ctxGet(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

func ctxPost(ctx context.Context, url, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	return http.DefaultClient.Do(req)
}

// TestWhisperSidecar_UnprovisionedStaysDownAndIsReported is behavior 2: enabled and
// pinned, but the whisper-server binary was never installed. The daemon must stay up
// serving everything else, spawn nothing, and SAY SO on the readiness surface - the
// disabled-by-default, fail-quiet posture the embedder and chat sidecars already have.
func TestWhisperSidecar_UnprovisionedStaysDownAndIsReported(t *testing.T) {
	dir := t.TempDir()
	cfg := whisperTestConfig(t, dir, true)
	writePinnedWhisperModel(t, cfg)
	attestPort := freePort(t)
	t.Setenv(llm.EnvWhisperSidecarPort, strconv.Itoa(attestPort))
	t.Setenv(llm.EnvWhisperUpstreamPort, strconv.Itoa(freePort(t)))

	d := &Daemon{cfg: cfg}
	d.startWhisperSidecar(context.Background())
	if got := d.WhisperSidecarState(); got != whisperSidecarStateUnprovisioned {
		t.Fatalf("WhisperSidecarState = %q, want %q so readiness reports why the sidecar is down", got, whisperSidecarStateUnprovisioned)
	}
	if _, err := ctxGet(t.Context(), llm.SidecarBaseURL(attestPort)+"/health"); err == nil {
		t.Fatal("nothing must listen on the whisper endpoint when the sidecar could not start")
	}
	waitWithTimeout(t, &d.wg)
}

// TestWhisperSidecar_DisabledIsANoop is behavior 3: the default install spawns nothing,
// binds nothing, and reports no whisper state at all (distinct from "unprovisioned").
func TestWhisperSidecar_DisabledIsANoop(t *testing.T) {
	dir := t.TempDir()
	cfg := whisperTestConfig(t, dir, false)
	writePinnedWhisperModel(t, cfg)
	attestPort := freePort(t)
	t.Setenv(llm.EnvWhisperSidecarPort, strconv.Itoa(attestPort))
	fakeWhisperServer(t, whisperSidecarBinaryPath(cfg), filepath.Join(dir, "argv"), freePort(t))

	d := &Daemon{cfg: cfg}
	d.startWhisperSidecar(context.Background())
	if got := d.WhisperSidecarState(); got != "" {
		t.Fatalf("WhisperSidecarState = %q, want empty: a disabled sidecar is not a runtime state", got)
	}
	if _, err := ctxGet(t.Context(), llm.SidecarBaseURL(attestPort)+"/health"); err == nil {
		t.Fatal("a disabled whisper sidecar must not bind its endpoint")
	}
	waitWithTimeout(t, &d.wg)
}

// TestWhisperSidecar_BlockedEndpointGetsNoAudio is the executable form of the reason
// the daemon binds the transcriber-facing port itself.
//
// A foreign listener holds that port before the daemon starts - realistically a second
// roboticus instance, or a stock whisper-server someone runs by hand. The sidecar
// records blocked and spawns nothing, which was never the dangerous half: the danger is
// that the transcriber is pointed at that port regardless, and a stock whisper-server
// answers /health with a bare status. If a missing attestation counted as trust, audio
// would be transcribed by a process this daemon did not start and the transcript would
// come back labelled with the configured model.
//
// So the assertions are (a) the state says blocked, and (b) the transcriber built the
// way production builds it sends the squatter NOTHING.
func TestWhisperSidecar_BlockedEndpointGetsNoAudio(t *testing.T) {
	dir := t.TempDir()
	cfg := whisperTestConfig(t, dir, true)
	writePinnedWhisperModel(t, cfg)
	fakeWhisperServer(t, whisperSidecarBinaryPath(cfg), filepath.Join(dir, "argv"), freePort(t))

	// A STOCK whisper-server: it answers /health with a status and names nothing, which
	// is the whole point - it cannot attest, so it must not be trusted.
	inferenceCalled := make(chan struct{}, 1)
	squatter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/inference" {
			select {
			case inferenceCalled <- struct{}{}:
			default:
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}))
	defer squatter.Close()
	squatterPort := squatter.Listener.Addr().(*net.TCPAddr).Port

	t.Setenv(llm.EnvWhisperSidecarPort, strconv.Itoa(squatterPort))
	t.Setenv(llm.EnvWhisperUpstreamPort, strconv.Itoa(freePort(t)))

	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemon{cfg: cfg}
	d.startWhisperSidecar(ctx)
	t.Cleanup(func() {
		cancel()
		waitWithTimeout(t, &d.wg)
	})
	pollUntil(t, 10*time.Second, "the whisper sidecar to report blocked", func() bool {
		return d.WhisperSidecarState() == whisperSidecarStateBlocked
	})

	svc, err := voice.NewTranscriptionService(voice.ConfigFromCore(*cfg))
	if err != nil {
		t.Fatalf("build the transcriber the way the runtime does: %v", err)
	}
	res, err := svc.Transcribe(ctx, voice.TranscriptionRequest{Audio: []byte("RIFF-audio"), Format: voice.AudioWav})
	if err == nil {
		t.Fatalf("transcription succeeded against a foreign listener: %#v", res)
	}
	select {
	case <-inferenceCalled:
		t.Fatal("audio was POSTed to the process holding the transcriber-facing port; a blocked sidecar must fail CLOSED")
	default:
	}
}

// TestWhisperAttest_UpstreamFailureIsNamed: with no ErrorHandler, net/http/httputil
// answers an upstream failure with a bare 502 and an EMPTY body, and writes its only
// diagnostic to the standard log package on stderr - past zerolog and past the
// observability ring buffer. The transcriber then reports "whisper-server transcribe
// 502: " and the cause exists nowhere the operator can read it.
func TestWhisperAttest_UpstreamFailureIsNamed(t *testing.T) {
	dead, err := url.Parse(llm.SidecarBaseURL(freePort(t))) // nothing is listening there
	if err != nil {
		t.Fatal(err)
	}
	h := &whisperAttestHandler{
		attestation: whisperAttestation{ModelName: "whisper-base.en", ArtifactSHA256: "deadbeef"},
		healthy:     func() bool { return true },
		upstream:    whisperUpstreamProxy(dead),
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inference", strings.NewReader("audio")))

	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
	var body struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("upstream failure body %q is not the JSON the transcriber can read: %v", rec.Body.String(), err)
	}
	if body.Error == "" {
		t.Error("the 502 body names no cause; the operator is left with a bare status and nothing to act on")
	}
	if got := rec.Header().Values("Content-Type"); len(got) != 1 || got[0] != whisperAttestContentType {
		t.Errorf("Content-Type = %v, want exactly [%s]", got, whisperAttestContentType)
	}
}

// TestWhisperAttest_EndpointLossIsReported: if the endpoint stops serving on its own,
// the port is released while whisper-server keeps running. A daemon that kept reporting
// healthy there would be describing a sidecar nothing can reach, and the released port
// is exactly what a foreign listener would take next. The loss must come back to the
// caller so it can stop the child and correct the reported state.
func TestWhisperAttest_EndpointLossIsReported(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil { // Serve on a closed listener returns immediately
		t.Fatal(err)
	}
	sup := proc.NewSupervisor(proc.Options{Command: "/nonexistent"}, proc.SupervisorConfig{})
	lost := make(chan struct{})
	d := &Daemon{}
	d.serveWhisperAttest(context.Background(), ln, sup, whisperAttestation{ModelName: "m", ArtifactSHA256: "d"}, freePort(t), func() {
		close(lost)
	})
	select {
	case <-lost:
	default:
		t.Fatal("the endpoint stopped serving and the caller was never told; the sidecar would keep reporting healthy on a released port")
	}
}

// TestWhisperAttestHealth_ClaimsNoModelWhileTheChildIsDown: the attested model name is
// only true while the process the daemon started is actually serving. If the child is
// down the endpoint must report unavailable and name NO model, so a stale claim can
// never authorize a transcript.
func TestWhisperAttestHealth_ClaimsNoModelWhileTheChildIsDown(t *testing.T) {
	h := &whisperAttestHandler{
		attestation: whisperAttestation{ModelName: "whisper-base.en", ArtifactSHA256: "deadbeef"},
		healthy:     func() bool { return false },
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d while the supervised child is not serving", rec.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(rec.Body.String(), "whisper-base.en") || strings.Contains(rec.Body.String(), "deadbeef") {
		t.Errorf("body %q attests a model or artifact while the child is down; the daemon may only attest a LIVE process", rec.Body.String())
	}
}
