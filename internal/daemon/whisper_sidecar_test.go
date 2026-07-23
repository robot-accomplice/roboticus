package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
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
// It also pins the thing this task exists to prevent: stock whisper-server reports no
// loaded model, so the transcriber's model-mismatch guard would be a dormant seam that
// can never fire in production. The daemon therefore OWNS the endpoint the transcriber
// talks to and answers /health with the model it launched - asserted here both ways
// (matching name transcribes, mismatched name refuses).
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
		Status string `json:"status"`
		Model  string `json:"model"`
	}
	pollUntil(t, 20*time.Second, "the whisper sidecar to report healthy", func() bool {
		resp, err := http.Get(baseURL + "/health") //nolint:noctx // bounded by the poll deadline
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

	res, err := voice.NewWhisperServerTranscriber(baseURL, cfg.Voice.WhisperSidecarModelName, nil).
		Transcribe(ctx, voice.TranscriptionRequest{Audio: []byte("RIFF-audio"), Format: voice.AudioWav})
	if err != nil {
		t.Fatalf("transcribe through the daemon-owned endpoint: %v", err)
	}
	if res.Text != whisperHelperTranscript {
		t.Errorf("transcript = %q, want %q from the supervised whisper-server", res.Text, whisperHelperTranscript)
	}
	if res.Backend != voice.BackendWhisperServer || res.Model != cfg.Voice.WhisperSidecarModelName {
		t.Errorf("transcript attributed to backend %q model %q, want %q/%q", res.Backend, res.Model, voice.BackendWhisperServer, cfg.Voice.WhisperSidecarModelName)
	}

	if _, err := voice.NewWhisperServerTranscriber(baseURL, "some-other-whisper", nil).
		Transcribe(ctx, voice.TranscriptionRequest{Audio: []byte("RIFF-audio"), Format: voice.AudioWav}); err == nil {
		t.Fatal("a transcriber pinned to a different model must be refused by the attested /health, not served")
	}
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
	if _, err := http.Get(llm.SidecarBaseURL(attestPort) + "/health"); err == nil { //nolint:noctx // one immediate probe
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
	if _, err := http.Get(llm.SidecarBaseURL(attestPort) + "/health"); err == nil { //nolint:noctx // one immediate probe
		t.Fatal("a disabled whisper sidecar must not bind its endpoint")
	}
	waitWithTimeout(t, &d.wg)
}

// TestWhisperAttestHealth_ClaimsNoModelWhileTheChildIsDown: the attested model name is
// only true while the process the daemon started is actually serving. If the child is
// down the endpoint must report unavailable and name NO model, so a stale claim can
// never authorize a transcript.
func TestWhisperAttestHealth_ClaimsNoModelWhileTheChildIsDown(t *testing.T) {
	h := &whisperAttestHandler{modelName: "whisper-base.en", healthy: func() bool { return false }}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d while the supervised child is not serving", rec.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(rec.Body.String(), "whisper-base.en") {
		t.Errorf("body %q names a model while the child is down; the daemon may only attest a LIVE process", rec.Body.String())
	}
}
