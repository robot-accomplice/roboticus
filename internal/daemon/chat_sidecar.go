package daemon

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
	"roboticus/internal/llm"
	"roboticus/internal/proc"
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
// Note on registration: the bundled-chat route is ALWAYS registered as a routing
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
	d.launchChatSidecar(ctx, binPath, spec, resolveChatTuning(d.cfg))
}

// launchChatSidecar runs the chat sidecar under a CANCELABLE child of parentCtx, tracking
// its cancel + a done channel so RestartChatSidecar can stop-and-wait before relaunching
// (the new process must not race the loopback port the old one held). The goroutine joins
// the daemon WaitGroup so shutdown reaps it.
func (d *Daemon) launchChatSidecar(parentCtx context.Context, binPath string, spec llm.GGUFSpec, tuning chatSidecarTuning) {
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
	if gpuBin := llm.ChatSidecarGPUBinaryPath(d.cfg); gpuBin != "" {
		healed, exErr := llm.EnsureSidecarBinaryExecutable(gpuBin)
		if exErr != nil {
			log.Warn().Str("gpu_bin", gpuBin).Err(exErr).Msg("bundled chat host GPU (Vulkan) binary not usable; using the CPU binary")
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
				log.Info().Str("backend", "vulkan-gpu").Msg("bundled chat host serving on the GPU (Vulkan) binary")
				d.publishChatBackend("vulkan-gpu")
				<-gpuDone   // GPU served; keep it until ctx is cancelled (restart/shutdown)
				cancelGPU() // releases the context; a no-op here since ctx is already done
				return
			case <-startErr:
				log.Warn().Str("gpu_bin", gpuBin).Msg("bundled chat host GPU (Vulkan) binary failed to start (no libvulkan loader / broken driver); falling back to the CPU binary")
			case <-probeTimer.C:
				log.Warn().Str("gpu_bin", gpuBin).Dur("window", probeWindow).Msg("bundled chat host GPU (Vulkan) binary did not serve in time; falling back to the CPU binary")
			case <-ctx.Done():
				cancelGPU()
				<-gpuDone
				return
			}
			cancelGPU()
			<-gpuDone
		}
	}
	// CPU binary (and macOS Metal, which is in the CPU binary) -- the always-works fallback.
	d.runChatSidecar(ctx, cpuBin, spec, tuning, func() { d.publishChatBackend(chatCPUBackendLabel()) }, nil)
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
// /status can report which binary actually served (vulkan-gpu / metal / cpu).
func (d *Daemon) publishChatBackend(backend string) {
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
	ggufPath := llm.BundledGGUFPath(d.cfg, spec)
	if err := llm.ProvisionGGUF(ctx, spec, ggufPath, provisionHTTPClient(), func(msg string) {
		log.Info().Str("chat_host", "provision").Msg(msg)
	}, nil); err != nil {
		log.Error().Err(err).Msg("chat host GGUF provisioning failed; local chat route stays unavailable")
		return
	}

	port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
	log.Info().Int("threads", tuning.Threads).Int("ctx_size", tuning.CtxSize).Int("gpu_layers", tuning.GpuLayers).Bool("flash_attn", tuning.FlashAttn).Int("port", port).
		Msg("bundled chat host: resolved llama-server tuning (host-adaptive; override via models.local_chat_host.{threads,ctx_size,batch_size,ubatch_size,gpu_layers,flash_attn})")
	sup := proc.NewSupervisor(
		proc.Options{
			Command:     binPath,
			Args:        chatLlamaServerArgs(ggufPath, port, tuning),
			Env:         sidecarLibraryEnv(binPath), // reused: DYLD/LD_LIBRARY_PATH for the bundled libs
			StderrLimit: proc.DefaultStderrLimit,
			Sandbox:     d.cfg.SandboxApplier(),
		},
		proc.SupervisorConfig{
			Health: func(hctx context.Context) error { return probeChatHealth(hctx, port) },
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
// chatSidecarTuning is the resolved, config-overridable llama-server invocation
// tuning for the chat sidecar. Every value is config-driven (models.local_chat_host.*)
// with a 0=AUTO fallback to the built-in default, so nothing is hardcoded at the call
// site. Resolved once per (re)launch by resolveChatTuning.
type chatSidecarTuning struct {
	Threads         int
	CtxSize         int
	BatchSize       int
	UbatchSize      int
	GpuLayers       int
	FlashAttn       bool
	ReasoningBudget int
}

// resolveChatTuning maps config (with its 0/nil=AUTO knobs) to the concrete
// llama-server tuning, applying the built-in defaults wherever the operator left a
// knob unset. The host-ADAPTIVE knobs (RAM-sized --ctx-size, backend-gated
// --flash-attn) are derived by the mechanic-owned functions in sidecar_tuning.go
// from a host snapshot (internal/hardware), so the same derivation the daemon launches
// is the one the mechanic reports.
func resolveChatTuning(cfg *core.Config) chatSidecarTuning {
	return resolveChatTuningFor(cfg, hardware.Detect(context.Background(), cfg))
}

// resolveChatTuningFor is resolveChatTuning with the host snapshot injected, so the
// host-adaptive derivation is deterministically testable without touching the real
// machine. resolveChatTuning passes a live hardware.Detect; the mechanic passes the
// assessment it already computed.
func resolveChatTuningFor(cfg *core.Config, a hardware.Assessment) chatSidecarTuning {
	lh := cfg.Models.LocalChatHost
	ctxSize := deriveChatCtxSize(lh.CtxSize, a.TotalRAMBytes)
	return chatSidecarTuning{
		Threads:         resolveChatThreads(cfg),
		CtxSize:         ctxSize,
		BatchSize:       knobOrDefault(lh.BatchSize, chatBatchSize),
		UbatchSize:      knobOrDefault(lh.UbatchSize, chatUbatchSize),
		GpuLayers:       resolveGpuLayers(lh.GpuLayers, a.GPU, a.GPUBinaryBundled), // AUTO: full offload where it actually happens (Metal; Vulkan only with the GPU binary)
		FlashAttn:       resolveFlashAttn(lh.FlashAttn, a.GPU),
		ReasoningBudget: deriveReasoningBudget(lh.ReasoningBudget, ctxSize),
	}
}

// knobOrDefault returns the operator's explicit value when set (>0), else the default.
func knobOrDefault(knob, def int) int {
	if knob > 0 {
		return knob
	}
	return def
}

func chatLlamaServerArgs(ggufPath string, port int, t chatSidecarTuning) []string {
	slots := llm.SidecarChatSlots
	args := []string{
		"--model", ggufPath,
		"--ctx-size", strconv.Itoa(t.CtxSize * slots),
		"--batch-size", strconv.Itoa(t.BatchSize),
		"--ubatch-size", strconv.Itoa(t.UbatchSize),
		"--parallel", strconv.Itoa(slots),
		"--threads", strconv.Itoa(t.Threads),
		"--host", llm.SidecarHost,
		"--port", strconv.Itoa(port),
		// --jinja applies each GGUF's EMBEDDED chat template (Qwen ChatML / Llama / Ministral
		// [INST] / Gemma <start_of_turn> / ...) via minja, instead of llama.cpp's limited
		// built-in template detection, which silently mis-handles non-chatml templates and
		// produces a malformed prompt -> garbage -> a canned giveup. Makes the bundled host
		// model-portable across template families.
		"--jinja",
	}
	// --reasoning-budget bounds a "thinking" model's reasoning tokens so it cannot spend
	// the whole ctx window on reasoning_content and finish with an EMPTY answer
	// (finish_reason=length, content_len=0 — the observed ~62s empty pass). llama-server's
	// three generation knobs (--reasoning-budget, --n-predict, per-request max_tokens) all
	// default to unbounded, so with --jinja enabling thinking a hybrid model runs to n_ctx.
	// The paired --reasoning-budget-message is injected before the end-of-thinking tag when
	// the cap is hit, forcing a graceful final answer instead of a hard cut. Non-thinking
	// models emit no reasoning, so the cap is a no-op for them. -1 (unlimited) is emitted
	// explicitly only when the operator opts out of the cap. A zero (unresolved) budget
	// omits the flag entirely so a raw tuning never accidentally passes 0 (= disable
	// thinking); resolveChatTuning always resolves AUTO to a positive cap or -1.
	if t.ReasoningBudget != 0 {
		args = append(args, "--reasoning-budget", strconv.Itoa(t.ReasoningBudget))
		if t.ReasoningBudget > 0 {
			args = append(args, "--reasoning-budget-message", chatReasoningBudgetMessage)
		}
	}
	// GpuLayers 0 = AUTO: omit --n-gpu-layers so llama.cpp applies its own default
	// (full offload where Metal/CUDA/ROCm/Vulkan is present). A positive value CAPS it.
	if t.GpuLayers > 0 {
		args = append(args, "--n-gpu-layers", strconv.Itoa(t.GpuLayers))
	}
	// FlashAttn is mechanic-derived (resolveFlashAttn): on only where the bundled
	// binary supports it (Metal) or the operator forced it on, fail-safe off otherwise.
	// llama-server REQUIRES a value: --flash-attn <on|off|auto> (a bare --flash-attn
	// errors "expected value for argument" and the chat host never starts). Emit the
	// resolved decision explicitly — "off" is load-bearing because the binary now
	// DEFAULTS to "auto", which would enable flash-attn on the very backends
	// resolveFlashAttn deliberately turned it off for.
	if t.FlashAttn {
		args = append(args, "--flash-attn", "on")
	} else {
		args = append(args, "--flash-attn", "off")
	}
	return args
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
