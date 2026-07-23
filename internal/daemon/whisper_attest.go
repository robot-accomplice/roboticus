package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
	"roboticus/internal/proc"
)

// The transcriber refuses to transcribe when the endpoint reports a model other than
// the configured one. That guard is only worth anything if something actually reports
// a model: whisper.cpp's whisper-server does not - it has no /props, /models or
// loaded-model field anywhere in its HTTP surface, and it is a third-party binary this
// project does not patch. Pointing the transcriber straight at it would leave the
// guard permanently dormant and reduce the anti-ambiguity rule to "trust the launcher".
//
// So the daemon owns the endpoint the transcriber talks to. It answers /health itself,
// naming the model it launched whisper-server with, and forwards every other path to
// whisper-server upstream.
//
// What that guarantees: the name is asserted by the process that chose the model file,
// verified that file against its SHA256 pin, passed it on the command line, and is
// supervising the resulting child - and it is asserted ONLY while that child is
// serving. A second whisper-server holding the endpoint the transcriber uses cannot go
// unnoticed either: the daemon binds that port itself and refuses to run when it
// cannot (see runWhisperSidecar).
//
// What it does NOT guarantee: that whisper-server internally loaded the file it was
// handed. No endpoint it exposes can answer that, so the chain of custody is the
// SHA256-verified file plus the launch argv, not an in-process attestation.
const (
	whisperAttestHealthPath = "/health"
	// whisperAttestReadHeaderTimeout bounds header reads on the loopback endpoint.
	whisperAttestReadHeaderTimeout = 10 * time.Second
	// whisperAttestShutdownTimeout bounds the graceful drain at daemon shutdown.
	whisperAttestShutdownTimeout = 5 * time.Second
)

// whisperAttestHandler serves the transcriber-facing endpoint: /health is answered by
// the daemon with the launched model, everything else is proxied to whisper-server.
type whisperAttestHandler struct {
	modelName string
	healthy   func() bool
	upstream  http.Handler
}

func (h *whisperAttestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serving := h.healthy()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == whisperAttestHealthPath {
		if !serving {
			// No model is named while the child is not serving: an attestation is a claim
			// about a LIVE process, and a stale one would authorize a transcript against a
			// model that is not loaded.
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "unavailable"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "model": h.modelName})
		return
	}
	if !serving {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "unavailable"})
		return
	}
	h.upstream.ServeHTTP(w, r)
}

// serveWhisperAttest serves the attesting endpoint on ln until ctx is cancelled, then
// drains it. It runs under the daemon WaitGroup so shutdown reaps it with the
// supervised process it fronts.
func (d *Daemon) serveWhisperAttest(ctx context.Context, ln net.Listener, sup *proc.Supervisor, modelName string, upstreamPort int) {
	target, err := url.Parse(llm.SidecarBaseURL(upstreamPort))
	if err != nil {
		log.Error().Err(err).Msg("whisper sidecar upstream URL is unusable; the daemon-owned endpoint stays down")
		_ = ln.Close()
		return
	}
	srv := &http.Server{
		Handler: &whisperAttestHandler{
			modelName: modelName,
			healthy:   sup.Healthy,
			upstream:  httputil.NewSingleHostReverseProxy(target),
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
		return
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), whisperAttestShutdownTimeout)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
