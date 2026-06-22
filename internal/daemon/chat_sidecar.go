package daemon

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
	"roboticus/internal/proc"
)

// chatSidecarValidateTimeout bounds the one-shot generation validation run when
// the chat sidecar first reports healthy. Generation is slower than the
// embedder's tiny embed probe, so it gets a larger budget.
const chatSidecarValidateTimeout = 60 * time.Second

// startChatSidecar launches the bundled chat sidecar when the host is enabled AND
// a chat GGUF is configured AND the llama-server binary is provisioned. It is a
// no-op otherwise (disabled by default), so existing installs keep their exact
// behavior — degrade-not-regress, identical to startEmbedderSidecar. The
// provisioning + supervised llama-server run on the daemon runtime context under
// its WaitGroup so shutdown reaps them.
//
// Note on registration: the chat sidecar registers as a routing candidate at
// buildLLMService time (the provider + a fallback spec are injected into the
// immutable Service), because the router is built once at boot and has no
// runtime add-target seam. This supervisor only OWNS THE PROCESS and proves it
// generates; while the process is starting/unhealthy the route's loopback calls
// fail and the circuit breaker skips it — the router simply does not have a
// usable local route, never a fabricated one.
func (d *Daemon) startChatSidecar(ctx context.Context) {
	spec, enabled := llm.EffectiveChatHost(d.cfg)
	if !enabled {
		return
	}
	binPath := llm.SidecarBinaryPath(d.cfg)
	if _, err := os.Stat(binPath); err != nil {
		log.Warn().Str("path", binPath).
			Msg("bundled chat host enabled but llama-server is not provisioned; local chat route stays unavailable")
		return
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runChatSidecar(ctx, binPath, spec)
	}()
}

// runChatSidecar provisions the pinned chat GGUF, then supervises llama-server
// serving the OpenAI-compatible chat-completions API on a loopback port. On
// first healthy it runs a one-shot generation probe; the route is already
// registered, so a failed probe just logs (the breaker handles the unhealthy
// window). Blocks until ctx is cancelled.
func (d *Daemon) runChatSidecar(ctx context.Context, binPath string, spec llm.GGUFSpec) {
	ggufPath := llm.BundledGGUFPath(d.cfg, spec)
	if err := llm.ProvisionGGUF(ctx, spec, ggufPath, provisionHTTPClient(), func(msg string) {
		log.Info().Str("chat_host", "provision").Msg(msg)
	}, nil); err != nil {
		log.Error().Err(err).Msg("chat host GGUF provisioning failed; local chat route stays unavailable")
		return
	}

	port := llm.DefaultChatSidecarPort
	sup := proc.NewSupervisor(
		proc.Options{
			Command:     binPath,
			Args:        chatLlamaServerArgs(ggufPath, port),
			Env:         sidecarLibraryEnv(binPath), // reused: DYLD/LD_LIBRARY_PATH for the bundled libs
			StderrLimit: proc.DefaultStderrLimit,
			Sandbox:     d.cfg.SandboxApplier(),
		},
		proc.SupervisorConfig{
			Health: func(hctx context.Context) error { return probeChatHealth(hctx, port) },
			OnHealthy: func() {
				// /health proves the process is up; a one-shot completion proves it
				// actually GENERATES before we trust the route. The route is already a
				// routing candidate, so this is a diagnostic gate, not a binding swap.
				client, err := llm.NewClient(llm.SidecarChatProvider(port))
				if err != nil {
					log.Error().Err(err).Msg("chat host healthy but client build failed; local chat route may be unusable")
					return
				}
				probeCtx, cancel := context.WithTimeout(ctx, chatSidecarValidateTimeout)
				err = llm.ValidateSidecarGeneration(probeCtx, client)
				cancel()
				if err != nil {
					log.Error().Err(err).Msg("bundled chat host is up but failed generation validation; the route's calls will fail until it serves correctly")
					return
				}
				log.Info().Int("port", port).Msg("bundled chat host validated; local chat route live")
			},
			OnUnavailable: func() {
				log.Warn().Msg("bundled chat host unavailable; local chat route is down until it recovers")
			},
		},
	)
	d.chatSidecar.Store(sup)
	sup.Run(ctx)
}

// ChatSidecarState reports the chat sidecar supervisor's state for status
// surfaces, or "" when no chat sidecar is running. Read concurrently with the
// supervisor goroutine's Store, so the field is an atomic pointer.
func (d *Daemon) ChatSidecarState() string {
	if sup := d.chatSidecar.Load(); sup != nil {
		return sup.State().String()
	}
	return ""
}

// Resource bounds for the chat sidecar. Unlike the embedder (tiny ctx/batch for
// short embedding inputs), generation needs a real context window and a batch
// sized for prompt ingest. These are conservative generation-appropriate
// defaults: large enough to be a usable local route, bounded so a background
// host does not starve the host machine.
const (
	// chatCtxSize is the context window. Generous enough for a turn's prompt +
	// reply on a small local model, while keeping the KV/compute buffers bounded.
	chatCtxSize = 8192
	// chatBatchSize is the logical batch for prompt ingest.
	chatBatchSize = 512
	// chatUbatchSize is the physical batch — the dominant compute-buffer driver.
	chatUbatchSize = 256
	// chatThreads caps CPU threads so a background chat host does not saturate
	// every core.
	chatThreads = 4
)

// chatLlamaServerArgs builds the chat-server invocation: load the GGUF and serve
// the OpenAI-compatible chat-completions API on loopback with
// generation-appropriate context/batch (NOT the embedder's tiny caps and no
// --embedding flag). One parallel slot keeps memory bounded for a single-user
// background route.
func chatLlamaServerArgs(ggufPath string, port int) []string {
	return []string{
		"--model", ggufPath,
		"--ctx-size", strconv.Itoa(chatCtxSize),
		"--batch-size", strconv.Itoa(chatBatchSize),
		"--ubatch-size", strconv.Itoa(chatUbatchSize),
		"--parallel", "1",
		"--threads", strconv.Itoa(chatThreads),
		"--host", llm.SidecarHost,
		"--port", strconv.Itoa(port),
	}
}

// probeChatHealth is the supervisor health probe: a bounded GET of llama-server's
// /health on the chat port. Reuses the embedder's health-timeout and status-error
// contract.
func probeChatHealth(ctx context.Context, port int) error {
	hctx, cancel := context.WithTimeout(ctx, embedderSidecarHealthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, llm.SidecarHealthURL(port), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return &healthStatusError{status: resp.StatusCode}
	}
	return nil
}
