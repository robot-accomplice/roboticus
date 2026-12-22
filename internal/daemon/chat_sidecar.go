package daemon

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/llm"
	"kopos/internal/proc"
)

// chatSidecarValidateTimeout bounds a SINGLE generation validation attempt after
// the chat sidecar reports healthy. Generation is slower than the embedder's tiny
// embed probe, so it gets a larger budget.
const chatSidecarValidateTimeout = 60 * time.Second

// chatSidecarStopTimeout bounds how long RestartChatSidecar waits for the previous
// sidecar to fully exit (freeing the loopback port) before relaunching.
const chatSidecarStopTimeout = 15 * time.Second

// startChatSidecar launches the bundled chat sidecar when the host is enabled AND
// a chat GGUF is configured AND the llama-server binary is provisioned. It is a
// no-op otherwise (disabled by default), so existing installs keep their exact
// behavior — degrade-not-regress, identical to startEmbedderSidecar. The
// provisioning + supervised llama-server run on the daemon runtime context under
// its WaitGroup so shutdown reaps them.
//
// Note on registration: the bundled-llama.cpp route is ALWAYS registered as a routing
// candidate at buildLLMService time (a last-resort fallback), so this supervisor only
// OWNS THE PROCESS. While the process is stopped/starting/unhealthy the route's loopback
// calls fail and the circuit breaker skips it — the router simply has no usable local
// route, never a fabricated one. Because the route is always present, RestartChatSidecar
// can activate an installed/enabled model at runtime by swapping the process behind the
// stable loopback port, with no daemon restart and no router rebuild.
func (d *Daemon) startChatSidecar(ctx context.Context) {
	spec, enabled := llm.EffectiveChatHost(d.cfg)
	if !enabled {
		return
	}
	binPath := llm.SidecarBinaryPath(d.cfg)
	healed, err := llm.EnsureSidecarBinaryExecutable(binPath)
	if err != nil {
		log.Warn().Str("path", binPath).Err(err).
			Msg("bundled chat host enabled but llama-server is not provisioned/usable; local chat route stays unavailable")
		return
	}
	if healed {
		log.Warn().Str("path", binPath).Msg("chat llama-server was not executable (stripped exec bit from install/upgrade); restored 0755")
	}
	d.ensureBundledRuntimeSigned(binPath)
	d.launchChatSidecar(ctx, binPath, spec, resolveChatTuning(d.cfg))
	// GPU binaries are pulled a la carte (nothing bundled): fetch this host's preferred backend
	// in the background and hot-restart onto it. Non-blocking — the sidecar is already serving on
	// the CPU/Metal binary above.
	d.maybeProvisionPreferredGPUBackend()
}

// launchChatSidecar runs the chat sidecar under a CANCELABLE child of parentCtx, tracking
// its cancel + a done channel so RestartChatSidecar can stop-and-wait before relaunching
// (the new process must not race the loopback port the old one held). The goroutine joins
// the daemon WaitGroup so shutdown reaps it.
func (d *Daemon) launchChatSidecar(parentCtx context.Context, binPath string, spec llm.GGUFSpec, tuning chatSidecarTuning) {
	// wg.Add after Stop() has begun wg.Wait() panics. Stop sets stopping first, so
	// this load is the same shutdown gate daemon_agency.go and sidecar_quiesce.go use.
	if d.stopping.Load() {
		return
	}
	sidecarCtx, cancel := context.WithCancel(parentCtx)
	done := make(chan struct{})
	d.chatSidecarMu.Lock()
	d.chatSidecarStop = cancel
	d.chatSidecarDone = done
	d.chatSidecarMu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(done)
		d.runChatWithGPUFallback(sidecarCtx, binPath, spec, tuning)
	}()
}

// RestartChatSidecar stops the running chat sidecar (if any), reloads the on-disk config,
// and relaunches the sidecar for the now-effective model — so installing or enabling a
// model activates it WITHOUT a daemon restart (the route is always registered; this just
// swaps the process behind the stable loopback port). It is a no-op-to-stopped when the
// host is disabled. Whole restarts are serialized so two callers can't race the port; the
// breaker is left to its own recovery (a last-resort route is rarely tripped, and if it
// was, its recovery probe re-closes it once the fresh process serves).
func (d *Daemon) RestartChatSidecar(ctx context.Context) error {
	d.chatSidecarRestartMu.Lock()
	defer d.chatSidecarRestartMu.Unlock()

	d.chatSidecarMu.Lock()
	stop, done := d.chatSidecarStop, d.chatSidecarDone
	d.chatSidecarStop, d.chatSidecarDone = nil, nil
	d.chatSidecarMu.Unlock()
	if stop != nil {
		stop()
		if done != nil {
			stopTimer := time.NewTimer(chatSidecarStopTimeout)
			defer stopTimer.Stop()
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			case <-stopTimer.C:
				log.Warn().Msg("timed out waiting for the previous chat sidecar to stop; relaunching anyway (the supervisor will retry the port)")
			}
		}
	}

	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		return fmt.Errorf("reload config for chat host restart: %w", err)
	}
	spec, enabled := llm.EffectiveChatHost(&cfg)
	if !enabled {
		d.chatSidecar.Store(nil)
		log.Info().Msg("chat host disabled; sidecar stopped and not restarted")
		return nil
	}
	binPath := llm.SidecarBinaryPath(&cfg)
	healed, exErr := llm.EnsureSidecarBinaryExecutable(binPath)
	if exErr != nil {
		return fmt.Errorf("bundled llama-server not provisioned/usable at %s: %w", binPath, exErr)
	}
	if healed {
		log.Warn().Str("path", binPath).Msg("chat llama-server was not executable (stripped exec bit from install/upgrade); restored 0755")
	}
	d.launchChatSidecar(d.runtimeCtx, binPath, spec, resolveChatTuning(&cfg))
	log.Info().Str("model", spec.File).Msg("bundled chat host restarted at runtime; local chat route live without a daemon restart")
	return nil
}

// runChatWithGPUFallback tries the bundled GPU (Vulkan) chat binary first and FUNCTIONALLY probes it
// (the supervisor's /health + one-shot generation validation IS the probe): if it serves within
// chatGPUProbeWindow the GPU binary stays; on a start error (no libvulkan loader / broken driver) or
// a probe timeout it falls back to the CPU binary GRACEFULLY -- so a no-Vulkan / headless box never
// crash-loops, it just lands on the working CPU baseline. macOS has no GPU binary (Metal is in the
// CPU binary) so it goes straight to runChatSidecar. The fallback is INFORMED (logged + surfaced via
// the chat-sidecar state), never a silent degrade.
func (d *Daemon) runChatWithGPUFallback(ctx context.Context, cpuBin string, spec llm.GGUFSpec, tuning chatSidecarTuning) {
	// Provision the pinned GGUF up front on the durable ctx, BEFORE the probe-timed GPU attempt
	// below. chatGPUProbeWindowFor sizes its window for MODEL LOAD (base 90s + 4s/GB), but the GPU
	// goroutine runs ProvisionGGUF (the DOWNLOAD) inside that same probe-timed gpuCtx. For a large
	// model on anything but a fast link the download alone exceeds the load window (a ~8.5GB GGUF at
	// ~46MB/s is ~185s vs a 122s window), so the probe timer fires mid-download, cancels gpuCtx, and
	// aborts the in-flight download (context canceled) -- discarding the file so the model can NEVER
	// provision on the GPU path. Downloading here on ctx (cancelled only by daemon shutdown) means the
	// probe-timed serve times only the load; the inner ProvisionGGUF calls are then fast idempotent
	// no-ops (sha256 already matches). The download stays interruptible by shutdown via ctx.
	if valid, roErr := llm.EnsureGGUFCacheWritable(d.cfg, spec); roErr != nil {
		log.Error().Err(roErr).Msg("chat host GGUF provisioning refused (read-only shared cache); local chat route stays unavailable")
		return
	} else if !valid {
		if err := llm.ProvisionGGUF(ctx, spec, llm.BundledGGUFPath(d.cfg, spec), provisionHTTPClient(), func(msg string) {
			log.Info().Str("chat_host", "provision").Msg(msg)
		}, nil); err != nil {
			log.Error().Err(err).Msg("chat host GGUF provisioning failed; local chat route stays unavailable")
			return
		}
	}
	if gpuBin := llm.ChatSidecarGPUBinaryPath(d.cfg); gpuBin != "" {
		// The ACTUAL deployed backend (cuda/rocm/sycl/vulkan), so fallback logs name the real
		// backend that failed instead of a hardcoded "Vulkan" (an RCA-blind mislabel on an AMD/
		// NVIDIA box), and a vendor-native failure downgrades to Vulkan before CPU.
		deployedBackend, _ := llm.DeployedGPUBackend(d.cfg)
		backendLabel := string(deployedBackend)
		if backendLabel == "" {
			backendLabel = "gpu"
		}
		healed, exErr := llm.EnsureSidecarBinaryExecutable(gpuBin)
		if exErr != nil {
			log.Warn().Str("gpu_bin", gpuBin).Str("backend", backendLabel).Err(exErr).Msg("bundled chat host GPU binary not usable; falling back")
			d.maybeDowngradeGPUToVulkan(deployedBackend)
		} else {
			if healed {
				log.Warn().Str("gpu_bin", gpuBin).Msg("chat GPU llama-server was not executable; restored 0755")
			}
			gpuCtx, cancelGPU := context.WithCancel(ctx)
			served := make(chan struct{}, 1)
			startErr := make(chan struct{}, 1)
			gpuDone := make(chan struct{})
			go func() {
				defer close(gpuDone)
				d.runChatSidecar(gpuCtx, gpuBin, spec, tuning,
					func() {
						select {
						case served <- struct{}{}:
						default:
						}
					},
					func() {
						select {
						case startErr <- struct{}{}:
						default:
						}
					})
			}()
			// Backfill the model size from disk for the probe ONLY when the
			// operator's override omitted `size` (spec.Size == 0). Kept in a
			// local copy so the statted size never reaches ProvisionGGUF, whose
			// download size-mismatch check reads spec.Size (a sharded model's
			// on-disk sum would falsely fail a single-shard download).
			probeSpec := spec
			if probeSpec.Size == 0 {
				probeSpec.Size = chatGGUFOnDiskSize(d.cfg, spec)
			}
			probeWindow := chatGPUProbeWindowFor(probeSpec)
			probeTimer := time.NewTimer(probeWindow)
			defer probeTimer.Stop()
			select {
			case <-served:
				d.publishChatBackend(chatGPUBackendLabel(d.cfg))
				<-gpuDone   // GPU served; keep it until ctx is cancelled (restart/shutdown)
				cancelGPU() // releases the context; a no-op here since ctx is already done
				return
			case <-startErr:
				log.Warn().Str("gpu_bin", gpuBin).Str("backend", backendLabel).Msg("bundled chat host GPU binary failed to start (missing GPU driver/runtime loader or an incompatible binary); falling back")
			case <-probeTimer.C:
				log.Warn().Str("gpu_bin", gpuBin).Str("backend", backendLabel).Dur("window", probeWindow).Msg("bundled chat host GPU binary did not become generation-ready in time; falling back")
			case <-ctx.Done():
				cancelGPU()
				<-gpuDone
				return
			}
			cancelGPU()
			<-gpuDone
			// A vendor-native backend that failed downgrades to Vulkan before CPU; Vulkan/none is
			// terminal CPU (no loop).
			d.maybeDowngradeGPUToVulkan(deployedBackend)
		}
	}
	// CPU binary (and macOS Metal, which is in the CPU binary) -- the always-works fallback. Off
	// macOS this is a PURE-CPU llama-server, so it must not carry the GPU binary's
	// --n-gpu-layers (a CPU build offloads 0 regardless, so 999 is a dishonest no-op arg): zero it
	// so the launched args match what actually runs. On macOS the CPU binary IS Metal, so the
	// offload layer count is real and kept.
	cpuTuning := tuning
	if runtime.GOOS != "darwin" {
		cpuTuning.GpuLayers = 0
	}
	d.runChatSidecar(ctx, cpuBin, spec, cpuTuning, func() { d.publishChatBackend(chatCPUBackendLabel()) }, nil)
}

// chatGPUBackendLabel names the actual GPU offload backend serving (cuda/rocm/sycl/vulkan) from
// the provisioned bin-gpu marker, so /status reports the real backend instead of a hardcoded
// "vulkan-gpu". A pre-marker install (or unreadable marker) defaults to vulkan-gpu, the historic
// cross-vendor binary.
func chatGPUBackendLabel(cfg *core.Config) string {
	if backend, ok := llm.ReadGPUBackendMarker(cfg); ok {
		return string(backend) + "-gpu"
	}
	return "vulkan-gpu"
}

// chatCPUBackendLabel is the offload backend of the bundled CPU binary: macOS builds
// embed Metal (GPU), so the "CPU" binary is actually Metal-accelerated there; off-Mac it
// is plain CPU inference.
func chatCPUBackendLabel() string {
	if runtime.GOOS == "darwin" {
		return "metal"
	}
	return "cpu"
}

// publishChatBackend records the active chat-host offload backend on the LLM service so
// /status can report which binary actually served (vulkan-gpu / metal / cpu), and LOGS it
// so the fact survives into recorded state.
//
// The log line is not decoration (KOP-190 (#438)). Only the GPU path used to log, while the
// CPU/Metal path published silently — and macOS takes the CPU/Metal path, where the
// bundled binary is Metal-accelerated. So on the platform where offload status matters
// most, no artifact recorded whether offload happened, and a v1.7.0 gate RCA into local
// latency could not answer it. Publishing and logging in one place keeps every future
// backend from reintroducing the gap.
func (d *Daemon) publishChatBackend(backend string) {
	log.Info().
		Str("backend", backend).
		Bool("gpu_accelerated", llm.ChatHostBackendIsGPUAccelerated(backend)).
		Msg("bundled chat host: active offload backend")
	if d.llm != nil {
		d.llm.SetChatHostBackend(backend)
	}
}

// runChatSidecar provisions the pinned chat GGUF, then supervises llama-server
// serving the OpenAI-compatible chat-completions API on a loopback port. On
// first healthy it runs a one-shot generation probe; the route is already
// registered, so a failed probe just logs (the breaker handles the unhealthy
// window). Blocks until ctx is cancelled.
func (d *Daemon) runChatSidecar(ctx context.Context, binPath string, spec llm.GGUFSpec, tuning chatSidecarTuning, onServed, onStartErr func()) {
	d.chatSidecarStartFailed.Store(false)
	ggufPath := llm.BundledGGUFPath(d.cfg, spec)
	if valid, roErr := llm.EnsureGGUFCacheWritable(d.cfg, spec); roErr != nil {
		log.Error().Err(roErr).Msg("chat host GGUF provisioning refused (read-only shared cache); local chat route stays unavailable")
		return
	} else if !valid {
		if err := llm.ProvisionGGUF(ctx, spec, ggufPath, provisionHTTPClient(), func(msg string) {
			log.Info().Str("chat_host", "provision").Msg(msg)
		}, nil); err != nil {
			log.Error().Err(err).Msg("chat host GGUF provisioning failed; local chat route stays unavailable")
			return
		}
	}

	startupSpec := spec
	if startupSpec.Size == 0 {
		startupSpec.Size = chatGGUFOnDiskSize(d.cfg, spec)
	}
	startupTimeout := chatGPUProbeWindowFor(startupSpec)

	port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
	log.Info().Int("threads", tuning.Threads).Int("ctx_size", tuning.CtxSize).Int("gpu_layers", tuning.GpuLayers).Bool("flash_attn", tuning.FlashAttn).Dur("startup_timeout", startupTimeout).Int("port", port).
		Msg("bundled chat host: resolved llama-server tuning (host-adaptive; override via models.local_chat_host.{threads,ctx_size,batch_size,ubatch_size,gpu_layers,flash_attn,extra_args})")
	sup := proc.NewSupervisor(
		proc.Options{
			Command:     binPath,
			Args:        chatLlamaServerArgs(ggufPath, port, tuning),
			Env:         sidecarLibraryEnv(binPath), // reused: DYLD/LD_LIBRARY_PATH for the bundled libs
			StderrLimit: proc.DefaultStderrLimit,
			StderrTee:   sidecarStderrTee("chat"),
			Sandbox:     d.cfg.SandboxApplier(),
		},
		proc.SupervisorConfig{
			StartupTimeout: startupTimeout,
			Health:         func(hctx context.Context) error { return probeChatHealth(hctx, port) },
			Preflight:      proc.PortFree(port),
			OnHealthy: func() {
				// /health proves the process is up; before generation we confirm the
				// model actually has a USABLE chat template. --jinja applies each GGUF's
				// embedded template, but a GGUF that ships without one makes llama.cpp
				// silently fall back to built-in detection -> malformed prompt -> garbage
				// -> a canned giveup. That silent degrade is the failure this gate
				// prevents: a no-template model must FAIL LOUD via the same
				// never-silent-degrade path as a start error, not serve garbage.
				tmplCtx, tmplCancel := context.WithTimeout(ctx, embedderSidecarHealthTimeout)
				tmplErr := llm.ValidateSidecarChatTemplate(tmplCtx, port)
				tmplCancel()
				if tmplErr != nil {
					log.Error().Str("model", spec.File).Err(tmplErr).
						Msg("bundled chat host has no usable chat template; refusing to serve garbage (local chat route stays down)")
					if onStartErr != nil {
						onStartErr()
					}
					return
				}
				// Ask the running template whether it accepts a system message after the user turn.
				// Only a proven yes turns off system-message consolidation for this sidecar; a no or
				// an unknown keeps the strict-template-safe shape (see llm.ProbeSidecarAcceptsTrailingSystem).
				// Probed on every healthy start, so a restart onto another GGUF is re-measured.
				baseURL := llm.SidecarBaseURL(port)
				shapeCtx, shapeCancel := context.WithTimeout(ctx, embedderSidecarHealthTimeout)
				accepts, shapeErr := llm.ProbeSidecarAcceptsTrailingSystem(shapeCtx, port)
				shapeCancel()
				if shapeErr != nil {
					llm.ForgetTrailingSystemSupport(baseURL)
					log.Warn().Str("model", spec.File).Err(shapeErr).
						Msg("bundled chat host: could not probe whether the template accepts a trailing system message; keeping system-message consolidation")
				} else {
					llm.RecordTrailingSystemSupport(baseURL, accepts)
					log.Info().Str("model", spec.File).Bool("template_accepts_trailing_system", accepts).Bool("system_consolidation", !accepts).
						Msg("bundled chat host: probed chat-template message shape")
				}
				// A one-shot completion proves it actually GENERATES before we trust the
				// route. The route is already a routing candidate, so this is a diagnostic
				// gate, not a binding swap.
				client, err := llm.NewClient(llm.SidecarChatProvider(port))
				if err != nil {
					log.Error().Err(err).Msg("chat host healthy but client build failed; local chat route may be unusable")
					return
				}
				// Generation readiness LAGS /health for a large model: llama-server
				// answers /health (process up) seconds before the weights finish
				// loading enough to generate. A one-shot probe at first-healthy
				// therefore races readiness and, for a big GGUF, reliably sees empty
				// content then gives up -- stranding an otherwise-good GPU route on CPU
				// (recorded strixfeind GLM: health ok at ~11s, probe empty, then the
				// whole serve window elapsed with no retry). Retry until it generates or
				// ctx is cancelled; the caller's serve-probe window bounds the total wait
				// (then falls back to CPU), so a slow-loading model is validated once it
				// can actually generate instead of on the first health blip.
				err = retryUntilReady(ctx, chatGenerationProbeRetryInterval, func(pctx context.Context) error {
					probeCtx, cancel := context.WithTimeout(pctx, chatSidecarValidateTimeout)
					defer cancel()
					return llm.ValidateSidecarGeneration(probeCtx, client)
				})
				if err != nil {
					log.Error().Err(err).Msg("bundled chat host is up but never passed generation validation within the serve window; falling back")
					return
				}
				// A validated-healthy local route proves the provider serves, so close
				// any stale-open breaker now instead of leaving the SOLE local route
				// blocked until the cooldown elapses (the stuck-breaker outage: the
				// breaker tripped during the model's slow cold load and never
				// self-recovered while /health was 200 throughout). Respects an
				// operator force-open / credit trip — see RecoverBreakerOnHealth.
				if d.llm != nil && d.llm.RecoverBreakerOnHealth(llm.SidecarChatProviderName) {
					log.Info().Str("provider", llm.SidecarChatProviderName).Msg("bundled chat host healthy; cleared a stale-open circuit breaker on the local route")
				}
				log.Info().Int("port", port).Msg("bundled chat host validated; local chat route live")
				if onServed != nil {
					onServed()
				}
			},
			OnUnavailable: func() {
				log.Warn().Msg("bundled chat host unavailable; local chat route is down until it recovers")
			},
			OnStartError: func(diagnostic string) {
				// The model never reached healthy (failed to load / crashed on start).
				// Surface llama-server's own output so "stuck at starting" is diagnosable
				// instead of opaque — e.g. unsupported arch, bad GGUF, OOM.
				d.chatSidecarStartFailed.Store(true)
				log.Error().Str("model", spec.File).Str("llama_server", diagnostic).
					Msg("bundled chat host failed to start; the model did not become healthy")
				if onStartErr != nil {
					onStartErr()
				}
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
	// chatCtxSize is the context window. It must fit a REAL agent prompt plus the
	// reply: an interactive turn's prompt (system + memory + the mandatory tool
	// floor + history) is routinely ~13-14k tokens, so the prior 8192 rejected real
	// turns with HTTP 400 "exceeds the available context size". 16384 fits the
	// observed prompts with reply headroom while keeping the KV-cache footprint
	// roughly half of a 32k window — 32k on a 14B-class model would OOM a 16GB host
	// (the bundled-default target), and an OOM-killed sidecar is surfaced via the
	// supervisor's OnStartError rather than degrading silently. This is now the CEILING
	// of the mechanic-owned RAM-derived context (deriveChatCtxSize in sidecar_tuning.go):
	// ample-RAM hosts get this window, RAM-tight hosts get a proportionally smaller one.
	chatCtxSize = 16384
	// chatBatchSize is the logical batch for prompt ingest.
	chatBatchSize = 512
	// chatUbatchSize is the physical batch — the dominant compute-buffer driver.
	chatUbatchSize = 256
	// chatReasoningBudgetMessage is injected before the end-of-thinking tag when a thinking
	// model hits --reasoning-budget, forcing it to stop reasoning and emit its answer so a
	// budget hit degrades to a concise final answer instead of a hard, empty cut.
	chatReasoningBudgetMessage = "You have reached your thinking budget. Stop reasoning now and give your final answer directly and concisely."
)

// chatLlamaServerArgs builds the chat-server invocation: load the GGUF and serve
// the OpenAI-compatible chat-completions API on loopback with
// generation-appropriate context/batch (NOT the embedder's tiny caps and no
// --embedding flag). It serves llm.SidecarChatSlots = 1 slot: the host runs SERIAL,
// one inference at a time, so concurrent turns queue client-side (the chat provider's
// MaxConcurrency) rather than contending for compute on one CPU-bound local model and
// timing out under burst. The single slot keeps one full per-turn --ctx-size window
// with no multi-slot KV-cache multiplication. threads is the resolved CPU generation
// thread count (see resolveChatThreads): host-scaled, not a fixed value that
// throttled a large model on a many-core host.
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
