// Code organization: part of package daemon, split from chat_sidecar.go — the a-la-carte GPU
// backend provisioner that pulls the host's preferred GPU llama-server on demand.
package daemon

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

// gpuAutoProvisionTimeout bounds the background GPU-binary fetch+extract. Matches the mechanic's
// repair timeout; a large vendor-native archive over a slow link must have room, but a wedged
// download must not leak a goroutine forever.
const gpuAutoProvisionTimeout = 10 * time.Minute

// maybeProvisionPreferredGPUBackend kicks off a BACKGROUND, non-boot-blocking fetch of the GPU
// backend matching this host's detected silicon (vendor-native CUDA/ROCm/SYCL, else the
// cross-vendor Vulkan) when it is not already deployed, then hot-restarts the chat sidecar onto it.
//
// No GPU binary is bundled (operator directive, v1.3.9), so this is what makes a fresh install
// actually use its GPU: the sidecar starts immediately on the CPU/Metal binary, the correct GPU
// binary lands in the background, and RestartChatSidecar swaps onto it with no daemon restart. An
// offline or failed fetch leaves the box on the working CPU/Metal baseline (no crash) and is
// retried on the next boot. It is a no-op on macOS / CPU-only platforms (no fetchable GPU backend)
// and when the preferred backend is already deployed — so the post-restart re-entry returns
// immediately (marker match) and there is no provision→restart→provision loop. The in-flight guard
// bounds it to one background fetch at a time.
func (d *Daemon) maybeProvisionPreferredGPUBackend() {
	backend, ok := hardware.PreferredGPUBackend()
	if !ok {
		return // macOS (Metal in the CPU binary) or no fetchable GPU backend for this platform
	}
	if llm.IsGPUBackendUnusable(d.cfg, backend) {
		return // this vendor-native backend already failed at runtime; stay on the Vulkan downgrade
	}
	if deployed, present := llm.DeployedGPUBackend(d.cfg); present && deployed == backend {
		return // the host's preferred backend is already deployed
	}
	if !d.gpuProvisionInFlight.CompareAndSwap(false, true) {
		return // a provision is already running
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer d.gpuProvisionInFlight.Store(false)

		fetchCtx, cancel := context.WithTimeout(d.runtimeCtx, gpuAutoProvisionTimeout)
		defer cancel()

		log.Info().Str("backend", string(backend)).
			Msg("bundled chat host: fetching the a-la-carte GPU backend for this host's silicon (running on CPU/Metal until it lands)")
		provisioned, err := llm.ProvisionGPUBinaryBackend(fetchCtx, d.cfg, backend, llm.NewGPUProvisionClient(gpuAutoProvisionTimeout), nil)
		if err != nil {
			log.Warn().Str("backend", string(backend)).Err(err).
				Msg("bundled chat host: a-la-carte GPU backend fetch failed; staying on the CPU/Metal binary, will retry on next boot")
			return
		}
		if !provisioned {
			return // already present (raced another provisioner) — nothing to swap
		}
		log.Info().Str("backend", string(backend)).
			Msg("bundled chat host: fetched the a-la-carte GPU backend; hot-restarting the chat sidecar onto it")
		if err := d.RestartChatSidecar(d.runtimeCtx); err != nil {
			log.Warn().Str("backend", string(backend)).Err(err).
				Msg("bundled chat host: GPU backend fetched but the hot-restart failed; it will be used on the next daemon start")
		}
	}()
}

// maybeDowngradeGPUToVulkan implements the native→Vulkan→CPU fallback: when a VENDOR-NATIVE GPU
// binary (cuda/rocm/sycl) just failed at runtime, it records that backend unusable (so it is not
// re-fetched every boot), then async-provisions the cross-vendor Vulkan binary (which replaces the
// failed native one) and hot-restarts onto it — so a host that CAN run Vulkan recovers to a GPU
// path instead of being stranded on CPU. A Vulkan or absent backend is terminal CPU (no downgrade),
// so there is no downgrade loop. Called from the GPU-fail branches of runChatWithGPUFallback.
func (d *Daemon) maybeDowngradeGPUToVulkan(failed llm.GPUBackendID) {
	if failed == "" || failed == llm.GPUBackendIDVulkan {
		return // already the cross-vendor fallback (or none) — CPU is terminal
	}
	llm.MarkGPUBackendUnusable(d.cfg, failed)
	if !d.gpuProvisionInFlight.CompareAndSwap(false, true) {
		return
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer d.gpuProvisionInFlight.Store(false)

		fetchCtx, cancel := context.WithTimeout(d.runtimeCtx, gpuAutoProvisionTimeout)
		defer cancel()

		log.Warn().Str("failed_backend", string(failed)).
			Msg("bundled chat host: vendor-native GPU backend failed at runtime; downgrading to the cross-vendor Vulkan binary")
		provisioned, err := llm.ProvisionGPUBinaryBackend(fetchCtx, d.cfg, llm.GPUBackendIDVulkan, llm.NewGPUProvisionClient(gpuAutoProvisionTimeout), nil)
		if err != nil {
			log.Warn().Err(err).Msg("bundled chat host: Vulkan downgrade fetch failed; staying on the CPU/Metal binary")
			return
		}
		if !provisioned {
			return
		}
		if err := d.RestartChatSidecar(d.runtimeCtx); err != nil {
			log.Warn().Err(err).Msg("bundled chat host: Vulkan downgrade fetched but the hot-restart failed; it will be used on the next daemon start")
		}
	}()
}
