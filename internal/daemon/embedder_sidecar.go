package daemon

import (
	"context"
	"net/http"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
	"roboticus/internal/proc"
)

// embedderSidecarHealthTimeout bounds a single health probe so a hung llama-server
// can't stall the supervisor's health poll.
const embedderSidecarHealthTimeout = 3 * time.Second

// embedderSidecarValidateTimeout bounds the one-shot embedding validation run
// when the sidecar first reports healthy.
const embedderSidecarValidateTimeout = 15 * time.Second

// startEmbedderSidecar launches the bundled embedder sidecar when the engine is
// selected AND its binary has been provisioned. It is intentionally a no-op
// otherwise so existing installs (engine unset, or binary not yet shipped) keep
// the config-resolved embedder — degrade-not-regress. The GGUF download and the
// supervised llama-server run on the daemon's runtime context under its
// WaitGroup, so shutdown reaps them.
func (d *Daemon) startEmbedderSidecar(ctx context.Context) {
	if llm.EffectiveEmbeddingEngine(d.cfg) != llm.EngineBundled {
		return
	}
	binPath := llm.SidecarBinaryPath(d.cfg)
	healed, err := llm.EnsureSidecarBinaryExecutable(binPath)
	if err != nil {
		log.Warn().Str("path", binPath).Err(err).
			Msg("bundled embedder selected but llama-server is not provisioned/usable; staying on the config-resolved embedder")
		d.embedClient.MarkStartFailed("llama-server not provisioned or not executable")
		return
	}
	if healed {
		log.Warn().Str("path", binPath).Msg("embedder llama-server was not executable (stripped exec bit from install/upgrade); restored 0755")
	}
	d.ensureBundledRuntimeSigned(binPath)
	d.launchEmbedderSidecar(ctx, binPath)
}

// launchEmbedderSidecar runs the embedder sidecar under a CANCELABLE child of
// parentCtx, tracking its cancel + a done channel so QuiesceBundledSidecars can
// stop-and-wait it independently of full daemon shutdown (freeing the mapped
// embedder/bin files for an in-place upgrade). Mirrors launchChatSidecar; the
// goroutine joins the daemon WaitGroup so shutdown still reaps it.
func (d *Daemon) launchEmbedderSidecar(parentCtx context.Context, binPath string) {
	sidecarCtx, cancel := context.WithCancel(parentCtx)
	done := make(chan struct{})
	d.embedderSidecarMu.Lock()
	d.embedderSidecarStop = cancel
	d.embedderSidecarDone = done
	d.embedderSidecarMu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(done)
		d.runEmbedderSidecar(parentCtx, sidecarCtx, binPath)
	}()
}

// runEmbedderSidecar provisions the pinned GGUF, then supervises llama-server,
// binding the shared EmbeddingClient to the sidecar while it is healthy and
// honestly degrading back to the config-resolved embedder when it is not. Blocks
// until ctx is cancelled. daemonCtx is the daemon's own context: it tells a
// daemon shutdown apart from a sidecar-only stop (crash, upgrade quiesce).
func (d *Daemon) runEmbedderSidecar(daemonCtx, ctx context.Context, binPath string) {
	spec := llm.BundledNomicGGUF
	ggufPath := llm.BundledGGUFPath(d.cfg, spec)
	if valid, roErr := llm.EnsureGGUFCacheWritable(d.cfg, spec); roErr != nil {
		log.Error().Err(roErr).Msg("embedder GGUF provisioning refused (read-only shared cache); staying on the config-resolved embedder")
		d.embedClient.MarkStartFailed("read-only shared GGUF cache missing weight")
		return
	} else if !valid {
		if err := llm.ProvisionGGUF(ctx, spec, ggufPath, provisionHTTPClient(), func(msg string) {
			log.Info().Str("embedder", "provision").Msg(msg)
		}, nil); err != nil {
			log.Error().Err(err).Msg("embedder GGUF provisioning failed; staying on the config-resolved embedder")
			d.embedClient.MarkStartFailed("GGUF provisioning failed")
			return
		}
	}

	port := llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)
	sup := proc.NewSupervisor(
		proc.Options{
			Command:     binPath,
			Args:        llamaServerArgs(ggufPath, port, d.cfg.Memory.EmbedderExtraArgs...),
			Env:         sidecarLibraryEnv(binPath),
			StderrLimit: proc.DefaultStderrLimit, // capture llama-server logs for diagnostics
			StderrTee:   sidecarStderrTee("embedder"),
			Sandbox:     d.cfg.SandboxApplier(), // confine the supervised llama-server (no-op when disabled)
		},
		proc.SupervisorConfig{
			Health:    func(hctx context.Context) error { return probeEmbedderHealth(hctx, port) },
			Preflight: proc.PortFree(port),
			OnHealthy: func() {
				// /health only proves the process is up. Validate it produces
				// well-formed, meaningful nomic vectors BEFORE binding the shared
				// client — Embed silently falls back to the n-gram floor on error,
				// so binding a broken sidecar would quietly poison persisted
				// vectors. Validate against a throwaway client; bind only if valid.
				sidecarProvider := llm.SidecarProvider(port)
				probeCtx, cancel := context.WithTimeout(ctx, embedderSidecarValidateTimeout)
				err := llm.ValidateSidecarEmbeddings(probeCtx, llm.NewEmbeddingClient(sidecarProvider))
				cancel()
				if err != nil {
					log.Error().Err(err).Msg("bundled embedder sidecar is up but failed embedding validation; NOT binding; staying on fallback embedder")
					d.embedClient.MarkStartFailed("sidecar failed embedding validation")
					return
				}
				d.embedClient.BindProvider(sidecarProvider, llm.SidecarRuntimeToken(spec))
				// Reflect the live binding on the status surface: BindProvider swaps the
				// embedding client, but the dashboard/attention read the AppState tier,
				// which otherwise stays on the boot-time ngram-fallback and misreports a
				// healthy semantic embedder as degraded ("provision-embedder").
				if d.appState != nil {
					d.appState.SetEmbeddingTier(llm.EmbeddingTier{
						Mode:     llm.EmbedModeProvider,
						Provider: sidecarProvider.Name,
						Model:    sidecarProvider.EmbeddingModel,
						URL:      sidecarProvider.URL,
						IsLocal:  true,
					})
				}
				log.Info().Int("port", port).Msg("bundled embedder sidecar validated; bound semantic tier")
			},
			OnUnavailable: func() { d.onEmbedderSidecarUnavailable(daemonCtx) },
			OnStartError: func(diagnostic string) {
				// Surface llama-server output when the embedder never reaches healthy, so a
				// crash-on-load is diagnosable rather than a silent fall-back-to-n-gram.
				log.Error().Str("llama_server", diagnostic).
					Msg("bundled embedder sidecar failed to start; staying on the fallback embedder")
				d.embedClient.MarkStartFailed("llama-server failed to start")
			},
		},
	)
	d.embedderSidecar.Store(sup)
	sup.Run(ctx)
}

// EmbedderSidecarState reports the sidecar supervisor's state for status
// surfaces, or "" when no sidecar is running. Read concurrently with the
// supervisor goroutine's Store, so the field is an atomic pointer.
func (d *Daemon) EmbedderSidecarState() string {
	if sup := d.embedderSidecar.Load(); sup != nil {
		return sup.State().String()
	}
	return ""
}

// sidecarLibraryEnv points the dynamic linker at the directory holding
// llama-server, where its shared libs (libllama / libggml*) sit side by side in
// the bundled artifact. Without this the linker can't resolve them at exec.
// Windows needs nothing — it searches the executable's own directory first.
func sidecarLibraryEnv(binPath string) map[string]string {
	binDir := filepath.Dir(binPath)
	switch runtime.GOOS {
	case "darwin":
		return map[string]string{"DYLD_LIBRARY_PATH": binDir}
	case "windows":
		return nil
	default:
		return map[string]string{"LD_LIBRARY_PATH": binDir}
	}
}

// Resource bounds for the embedding sidecar. llama-server's defaults are tuned
// for chat generation (large context, many parallel slots, big batches) and
// over-allocate badly for embeddings — left unbounded it consumed ~70% of host
// RAM for a 274MB model. Embedding short texts needs none of that.
const (
	// sidecarCtxSize caps the context window (and thus the context/compute
	// buffer) to nomic-embed-text-v1.5's training length. Our inputs (memory
	// entries, queries, tool descriptions) are far shorter, so this never
	// truncates while keeping the buffer small.
	sidecarCtxSize = 2048
	// sidecarUbatchSize is the physical batch. It MUST cover the full context: an
	// embedding is a single sequence pooled in ONE physical batch, so llama-server
	// rejects (HTTP 500 "input too large to process; increase the physical batch
	// size") any input whose token count exceeds --ubatch-size. The prior modest
	// 512 sat below sidecarCtxSize, so every real input between 512 and 2048 tokens
	// (memory entries, doc chunks, session summaries) 500'd and the daemon silently
	// degraded that content to the n-gram floor (F4 root, 2026-06-27). Pinning ubatch
	// = ctx costs only ~tens of MB more buffer (768-dim model) and makes any input
	// within the context window embeddable.
	sidecarUbatchSize = sidecarCtxSize
)

// llamaServerArgs builds the embedding-server invocation: load the GGUF, serve
// the OpenAI-compatible embeddings API on loopback, mean-pool (nomic's pooling),
// and bound memory/CPU to embedding-appropriate sizes (see the constants).
func llamaServerArgs(ggufPath string, port int, extraArgs ...string) []string {
	args := []string{
		"--model", ggufPath,
		"--embedding",
		"--pooling", "mean",
		"--ctx-size", strconv.Itoa(sidecarCtxSize),
		"--batch-size", strconv.Itoa(sidecarCtxSize),
		"--ubatch-size", strconv.Itoa(sidecarUbatchSize),
		"--parallel", "1",
		// Host-scaled but capped low: the embedder is light (short inputs + a
		// background backfill sweep), so it leaves more headroom than the chat host.
		"--threads", strconv.Itoa(resolveEmbedderThreads()),
		"--host", llm.SidecarHost,
		"--port", strconv.Itoa(port),
	}
	return appendExtraArgs(args, extraArgs)
}

// provisionHTTPClient returns a client with NO overall timeout: the 274MB GGUF
// fetch can take minutes, so cancellation rides on the request context (same
// contract as the Ollama pull path), not a fixed deadline.
func provisionHTTPClient() *http.Client {
	return &http.Client{}
}

// probeEmbedderHealth is the supervisor health probe: a bounded GET of
// llama-server's /health. A non-200 or transport error is unhealthy.
func probeEmbedderHealth(ctx context.Context, port int) error {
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

type healthStatusError struct{ status int }

func (e *healthStatusError) Error() string {
	return "embedder health returned status " + strconv.Itoa(e.status)
}

// onEmbedderSidecarUnavailable handles the supervisor's "sidecar is down"
// signal. While the daemon runs, it re-resolves from config (a configured
// Ollama embedder, else the n-gram floor): an honest degrade, never a stale
// binding to the dead sidecar. At daemon shutdown (daemonCtx done) the signal is
// only the supervisor stopping, so it keeps the binding (KOP-404). A rebind there
// would probe with a dead context, log a false warning and re-embed every tool
// descriptor on the n-gram floor during drain.
func (d *Daemon) onEmbedderSidecarUnavailable(daemonCtx context.Context) {
	if daemonCtx.Err() != nil {
		log.Info().Msg("bundled embedder sidecar stopped for daemon shutdown; embedder binding unchanged")
		return
	}
	tier := d.embedClient.Rebind(daemonCtx, d.cfg, 30*time.Second)
	if d.appState != nil {
		d.appState.SetEmbeddingTier(tier)
	}
	log.Warn().Str("fell_back_to", tier.Mode).Msg("bundled embedder sidecar unavailable; rebound embedder")
}
