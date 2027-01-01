package daemon

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/proc"
)

const controllerSidecarHealthTimeout = 3 * time.Second

// startControllerSidecar launches the optional auxiliary/controller llama-server
// sidecar (KOP-59) when models.controller.enable is true, a controller GGUF is
// configured, and the llama-server binary is provisioned. It is a no-op otherwise
// (disabled by default, degrade-not-regress). The controller sidecar is never
// registered as a chat routing provider.
func (d *Daemon) startControllerSidecar(ctx context.Context) {
	spec, enabled := llm.EffectiveControllerHost(d.cfg)
	if !enabled {
		return
	}
	binPath := llm.SidecarBinaryPath(d.cfg)
	healed, err := llm.EnsureSidecarBinaryExecutable(binPath)
	if err != nil {
		log.Warn().Str("path", binPath).Err(err).
			Msg("bundled controller host enabled but llama-server is not provisioned/usable; controller sidecar stays unavailable")
		return
	}
	if healed {
		log.Warn().Str("path", binPath).Msg("controller llama-server was not executable; restored 0755")
	}
	d.ensureBundledRuntimeSigned(binPath)
	d.launchControllerSidecar(ctx, binPath, spec)
}

// launchControllerSidecar runs the controller sidecar under a cancelable child
// of parentCtx so QuiesceBundledSidecars can stop-and-wait it cleanly during
// upgrades, and joins the daemon WaitGroup so shutdown reaps it.
func (d *Daemon) launchControllerSidecar(parentCtx context.Context, binPath string, spec llm.GGUFSpec) {
	if d.stopping.Load() {
		return
	}
	sidecarCtx, cancel := context.WithCancel(parentCtx)
	done := make(chan struct{})
	d.controllerSidecarMu.Lock()
	d.controllerSidecarStop = cancel
	d.controllerSidecarDone = done
	d.controllerSidecarMu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(done)
		d.runControllerSidecar(sidecarCtx, binPath, spec)
	}()
}

// runControllerSidecar provisions the configured controller GGUF and supervises
// a compact loopback llama-server process on DefaultControllerSidecarPort.
func (d *Daemon) runControllerSidecar(ctx context.Context, binPath string, spec llm.GGUFSpec) {
	ggufPath := llm.BundledGGUFPath(d.cfg, spec)
	if valid, roErr := llm.EnsureGGUFCacheWritable(d.cfg, spec); roErr != nil {
		log.Error().Err(roErr).Msg("controller host GGUF provisioning refused (read-only shared cache); controller sidecar stays unavailable")
		return
	} else if !valid {
		if err := llm.ProvisionGGUF(ctx, spec, ggufPath, provisionHTTPClient(), func(msg string) {
			log.Info().Str("controller_host", "provision").Msg(msg)
		}, nil); err != nil {
			log.Error().Err(err).Msg("controller host GGUF provisioning failed; controller sidecar stays unavailable")
			return
		}
	}

	port := llm.SidecarPortFromEnv(llm.EnvControllerSidecarPort, llm.DefaultControllerSidecarPort)
	sup := proc.NewSupervisor(
		proc.Options{
			Command:     binPath,
			Args:        controllerLlamaServerArgs(ggufPath, port, d.cfg),
			Env:         sidecarLibraryEnv(binPath),
			StderrLimit: proc.DefaultStderrLimit,
			StderrTee:   sidecarStderrTee("controller"),
			Sandbox:     d.cfg.SandboxApplier(),
		},
		proc.SupervisorConfig{
			Health:    func(hctx context.Context) error { return probeControllerHealth(hctx, port) },
			Preflight: proc.PortFree(port),
			OnHealthy: func() {
				if d.llm != nil {
					if client, err := llm.ControllerClient(port); err == nil {
						d.llm.SetShadowController(client, spec.File)
					} else {
						log.Warn().Err(err).Int("port", port).Msg("bundled controller sidecar healthy but client init failed")
					}
				}
				log.Info().Int("port", port).Str("model", spec.File).
					Msg("bundled controller sidecar healthy")
			},
			OnUnavailable: func() {
				if d.llm != nil {
					d.llm.SetShadowController(nil, "")
				}
				log.Warn().Int("port", port).Str("model", spec.File).
					Msg("bundled controller sidecar unavailable")
			},
			OnStartError: func(diagnostic string) {
				log.Error().Str("llama_server", diagnostic).
					Msg("bundled controller sidecar failed to start")
			},
		},
	)
	d.controllerSidecar.Store(sup)
	sup.Run(ctx)
}

// ControllerSidecarState reports the controller sidecar supervisor's state for
// status surfaces, or "" when no controller sidecar is running.
func (d *Daemon) ControllerSidecarState() string {
	if sup := d.controllerSidecar.Load(); sup != nil {
		return sup.State().String()
	}
	return ""
}

// controllerLlamaServerArgs builds the compact llama-server arguments for the
// auxiliary/controller sidecar (small context, single parallel slot, bounded threads).
func controllerLlamaServerArgs(ggufPath string, port int, cfg *core.Config) []string {
	ctxSize := llm.DefaultControllerCtxSize
	threads := resolveEmbedderThreads()
	if cfg != nil {
		if cfg.Models.Controller.CtxSize > 0 {
			ctxSize = cfg.Models.Controller.CtxSize
		}
		if cfg.Models.Controller.Threads > 0 {
			threads = cfg.Models.Controller.Threads
		}
	}
	return []string{
		"--model", ggufPath,
		"--ctx-size", strconv.Itoa(ctxSize),
		"--batch-size", strconv.Itoa(llm.DefaultControllerBatchSize),
		"--parallel", "1",
		"--threads", strconv.Itoa(threads),
		"--host", llm.SidecarHost,
		"--port", strconv.Itoa(port),
	}
}

func probeControllerHealth(ctx context.Context, port int) error {
	hctx, cancel := context.WithTimeout(ctx, controllerSidecarHealthTimeout)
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
		return fmt.Errorf("controller health returned status %d", resp.StatusCode)
	}
	return nil
}
