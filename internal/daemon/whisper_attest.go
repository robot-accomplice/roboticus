package daemon

import (
	"context"
	"encoding/json"
	"errors"
	stdlog "log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
	"roboticus/internal/proc"
)

// The transcriber refuses to transcribe unless the endpoint it talks to attests the
// artifact it is serving. That is only worth anything if something actually attests:
// whisper.cpp's whisper-server does not - it has no /props, /models or loaded-model
// field anywhere in its HTTP surface, and it is a third-party binary this project does
// not patch. Pointing the transcriber straight at it would leave the check permanently
// dormant and reduce the anti-ambiguity rule to "trust the launcher".
//
// So the daemon owns the endpoint the transcriber talks to. It answers /health itself,
// naming the model it launched whisper-server with AND the SHA256 it measured off the
// model file on disk, and forwards every other path to whisper-server upstream.
//
// What that guarantees: the attestation is asserted by the process that chose the model
// file, verified it against its SHA256 pin, passed it on the command line, and is
// supervising the resulting child - and it is asserted ONLY while that child is
// serving. The digest is MEASURED from the bytes (llm.FileSHA256), not echoed from
// config, so it is a fact about the artifact rather than a restatement of the caller's
// own configuration: a daemon serving a stale or different artifact than the caller
// pinned fails the comparison. And an endpoint that cannot produce this attestation is
// refused, so a foreign listener holding the transcriber-facing port (a stock
// whisper-server, or any listener not serving the pinned artifact) never receives audio
// - the sidecar itself also refuses to run when it cannot bind that port, see
// runWhisperSidecar.
//
// What it does NOT guarantee: that whisper-server internally loaded the file it was
// handed. No endpoint it exposes can answer that, so the chain of custody is the
// measured, SHA256-verified file plus the launch argv, not an in-process attestation.
const (
	whisperAttestHealthPath = "/health"
	// whisperAttestContentType is the media type of every response the DAEMON writes
	// here. It is set only on those: httputil.ReverseProxy copies the upstream headers
	// and ADDS to whatever is already on the ResponseWriter, so setting it up front
	// gives every proxied response two Content-Type values.
	whisperAttestContentType = "application/json"
	// whisperAttestReadHeaderTimeout bounds header reads on the loopback endpoint.
	whisperAttestReadHeaderTimeout = 10 * time.Second
	// whisperAttestShutdownTimeout bounds the graceful drain at daemon shutdown.
	whisperAttestShutdownTimeout = 5 * time.Second
)

// whisperAttestation is what the daemon asserts about the sidecar it is supervising:
// the model name every transcript is labelled with, and the digest measured off the
// artifact that model name refers to.
type whisperAttestation struct {
	// ModelName is the config-pinned identifier whisper-server was launched with. It
	// is the forensic label, not the integrity control.
	ModelName string
	// ArtifactSHA256 is the lowercase-hex digest measured from the provisioned model
	// file. It is the integrity control: the transcriber compares it against its own
	// pin, and the daemon's side of that comparison comes from bytes it read.
	ArtifactSHA256 string
}

// whisperAttestHandler serves the transcriber-facing endpoint: /health is answered by
// the daemon with the attestation above, everything else is proxied to whisper-server.
type whisperAttestHandler struct {
	attestation whisperAttestation
	healthy     func() bool
	upstream    http.Handler
}

func (h *whisperAttestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serving := h.healthy()
	if r.URL.Path == whisperAttestHealthPath {
		if !serving {
			// Nothing is attested while the child is not serving: an attestation is a claim
			// about a LIVE process, and a stale one would authorize a transcript against a
			// model that is not loaded.
			writeWhisperAttestJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		writeWhisperAttestJSON(w, http.StatusOK, map[string]string{
			"status":          "ok",
			"model":           h.attestation.ModelName,
			"artifact_sha256": h.attestation.ArtifactSHA256,
		})
		return
	}
	if !serving {
		writeWhisperAttestJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	h.upstream.ServeHTTP(w, r)
}

// writeWhisperAttestJSON writes one of the daemon's OWN responses. Every caller is a
// branch the daemon answers itself, which is why the content type is set here and
// nowhere near the proxied path.
func writeWhisperAttestJSON(w http.ResponseWriter, status int, payload map[string]string) {
	w.Header().Set("Content-Type", whisperAttestContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// whisperUpstreamProxy builds the reverse proxy to whisper-server with its failures
// made visible. Without both hooks below an upstream failure is a bare 502 with an
// empty body, and its only diagnostic goes to the standard library's log package on
// stderr - outside zerolog and outside the observability ring buffer, so the operator
// sees "whisper-server transcribe 502: " and nothing else anywhere.
func whisperUpstreamProxy(target *url.URL) http.Handler {
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Error().Err(err).Str("path", r.URL.Path).Str("upstream", target.String()).
			Msg("whisper sidecar upstream request failed; the transcription did not reach whisper-server")
		writeWhisperAttestJSON(w, http.StatusBadGateway, map[string]string{
			"status": "upstream_failed",
			"error":  err.Error(),
		})
	}
	proxy.ErrorLog = stdlog.New(whisperProxyLogWriter{}, "", 0)
	return proxy
}

// whisperProxyLogWriter routes net/http/httputil's own std-log output into zerolog, so
// proxy-internal diagnostics land on the same sink as everything else the daemon logs.
type whisperProxyLogWriter struct{}

func (whisperProxyLogWriter) Write(p []byte) (int, error) {
	log.Error().Str("component", "whisper-attest-proxy").Msg(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// serveWhisperAttest serves the attesting endpoint on ln until ctx is cancelled, then
// drains it. It runs under the daemon WaitGroup so shutdown reaps it with the
// supervised process it fronts. onLost is called when the endpoint stops serving on
// its own rather than because ctx was cancelled: the caller uses it to bring the
// supervised child down with the endpoint and to correct the reported state, because a
// released port plus a still-running child is a sidecar that reports healthy and
// cannot be reached.
func (d *Daemon) serveWhisperAttest(ctx context.Context, ln net.Listener, sup *proc.Supervisor, attestation whisperAttestation, upstreamPort int, onLost func()) {
	target, err := url.Parse(llm.SidecarBaseURL(upstreamPort))
	if err != nil {
		log.Error().Err(err).Msg("whisper sidecar upstream URL is unusable; the daemon-owned endpoint stays down")
		_ = ln.Close()
		onLost()
		return
	}
	srv := &http.Server{
		Handler: &whisperAttestHandler{
			attestation: attestation,
			healthy:     sup.Healthy,
			upstream:    whisperUpstreamProxy(target),
		},
		ReadHeaderTimeout: whisperAttestReadHeaderTimeout,
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error().Err(err).Msg("whisper sidecar endpoint stopped serving; speech-to-text is unreachable")
		}
		onLost()
		return
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), whisperAttestShutdownTimeout)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
