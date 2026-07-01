package admin

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

// gpuBinaryRepairTimeout bounds the on-demand GPU binary fetch+extract during a
// mechanic repair (the Vulkan llama-server archive is tens of MB; generous so a
// slow link finishes, ctx-cancellable so it never hangs the repair).
const gpuBinaryRepairTimeout = 10 * time.Minute

// repairGPUBinary pairs the GPU check with an actual repair: when the platform has a
// fetchable GPU (Vulkan) binary that is not yet deployed, it pulls the platform-
// specific binary on demand, SHA256-verifies it, and installs it into bin-gpu. This
// is what lets the base install stay light (the GPU binary is not bundled into every
// package; it is fetched at install/repair time for the target system). Read-only
// states (no GPU binary for this platform, or already deployed) report without a fetch.
func repairGPUBinary(ctx context.Context, cfg core.Config) mechanicRepairAction {
	const name = "gpu_binary"
	if !llm.GPUBinaryProvisionable() {
		return mechanicRepairAction{Name: name, Status: "skipped", Detail: "no separate GPU offload binary for this platform (macOS uses Metal; CPU-only elsewhere)"}
	}
	if llm.ChatSidecarGPUBinaryPath(&cfg) != "" {
		return mechanicRepairAction{Name: name, Status: "healthy", Detail: "GPU (Vulkan) binary already deployed at " + llm.ChatSidecarGPUBinaryDir(&cfg)}
	}
	fetchCtx, cancel := context.WithTimeout(ctx, gpuBinaryRepairTimeout)
	defer cancel()
	provisioned, err := llm.ProvisionGPUBinary(fetchCtx, &cfg, &http.Client{}, nil)
	switch {
	case err != nil:
		return mechanicRepairAction{Name: name, Status: "failed", Detail: "fetch GPU binary: " + err.Error()}
	case provisioned:
		return mechanicRepairAction{Name: name, Status: "repaired", Detail: "fetched and deployed the GPU (Vulkan) binary to " + llm.ChatSidecarGPUBinaryDir(&cfg)}
	default:
		return mechanicRepairAction{Name: name, Status: "healthy", Detail: "GPU (Vulkan) binary already deployed"}
	}
}

// runMechanicHardwareAssessment reports the host hardware assessment (RAM, CPU, GPU)
// and the hardware-recommended local chat model, the same internal/hardware.Detect
// that install uses, so the mechanic and install agree on "what can this machine
// run?". It is informational (no repair); the recommendation lets an operator see at a
// glance whether the box can run a larger local model than the one configured.
func runMechanicHardwareAssessment(ctx context.Context, cfg core.Config, report map[string]any, jsonOut bool) {
	a := hardware.Detect(ctx, &cfg)
	ramGB := float64(a.TotalRAMBytes) / (1 << 30)
	tuning := daemon.DescribeChatHostTuning(&cfg, a)
	report["hardware"] = map[string]any{
		"ram_gb":             ramGB,
		"physical_cores":     a.PhysicalCores,
		"usable_cores":       a.UsableCores,
		"gpu_backend":        string(a.GPU),
		"gpu_binary_bundled": a.GPUBinaryBundled,
		"recommended_model":  a.RecommendedChatModel.ID,
		"chat_host_tuning": map[string]any{
			"ctx_size":            tuning.CtxSize,
			"ctx_size_override":   tuning.CtxSizeOverride,
			"flash_attn":          tuning.FlashAttn,
			"flash_attn_override": tuning.FlashAttnOverride,
			"gpu_layers":          tuning.GpuLayers,
			"gpu_layers_override": tuning.GpuLayersOverride,
		},
		"gpu_offload_status": mechanicGPUStatus(a),
	}
	if jsonOut {
		return
	}
	printMechanicSection("Hardware assessment")
	printMechanicAction(mechanicRepairAction{Name: "memory", Status: "healthy", Detail: fmt.Sprintf("%.1f GB total RAM", ramGB)})
	printMechanicAction(mechanicRepairAction{Name: "cpu", Status: "healthy", Detail: fmt.Sprintf("%d physical cores (%d usable)", a.PhysicalCores, a.UsableCores)})
	printMechanicAction(mechanicRepairAction{Name: "gpu", Status: mechanicGPUStatus(a), Detail: mechanicGPUDetail(a)})
	printMechanicAction(mechanicRepairAction{Name: "recommended_chat_model", Status: "healthy", Detail: a.RecommendedChatModel.Label})
	printMechanicAction(mechanicRepairAction{Name: "chat_host_tuning", Status: "healthy", Detail: mechanicChatTuningDetail(tuning)})
}

// mechanicGPUStatus flags the one GPU state that needs operator action: a
// Vulkan-capable host whose GPU binary is not deployed, so the chat host runs CPU-bound
// at a large speed penalty even though the box could offload. The daemon cannot
// synthesize the GPU binary (it is an installer/release asset), so this is
// needs_manual_action (re-run the installer to deploy it), surfaced read-only in both
// `mechanic check` and `mechanic repair`. Every other state is healthy.
func mechanicGPUStatus(a hardware.Assessment) string {
	if a.GPU == hardware.GPUBackendVulkan && !a.GPUBinaryBundled {
		return "needs_manual_action"
	}
	return "healthy"
}

// mechanicChatTuningDetail renders the mechanic-owned host-adaptive chat-sidecar
// tuning: the RAM-derived context window and the backend-gated flash-attention
// decision, marking each "auto" (host-derived) or "override" (operator-pinned) so an
// operator sees at a glance which knobs the host derived vs which they fixed.
func mechanicChatTuningDetail(t daemon.ChatHostTuning) string {
	ctxSrc := "auto"
	if t.CtxSizeOverride {
		ctxSrc = "override"
	}
	faState := "off"
	if t.FlashAttn {
		faState = "on"
	}
	faSrc := "auto"
	if t.FlashAttnOverride {
		faSrc = "override"
	}
	gpuSrc := "auto"
	if t.GpuLayersOverride {
		gpuSrc = "override"
	}
	gpuState := "0 (CPU)"
	if t.GpuLayers > 0 {
		gpuState = fmt.Sprintf("%d (offload)", t.GpuLayers)
	}
	return fmt.Sprintf("ctx-size %d (%s), flash-attn %s (%s), gpu-layers %s (%s)", t.CtxSize, ctxSrc, faState, faSrc, gpuState, gpuSrc)
}

// mechanicGPUDetail renders the GPU backend honestly: Metal is confirmed on macOS;
// Vulkan is the platform backend used IF a compatible GPU is present (confirmed when
// the chat host starts, via its functional probe), with the binary's presence reported
// separately; otherwise CPU inference. It never reports a bare "GPU present": usable
// GPU is the runtime probe's call, not a static assessment's.
func mechanicGPUDetail(a hardware.Assessment) string {
	switch a.GPU {
	case hardware.GPUBackendMetal:
		return "Metal GPU acceleration (built into the bundled runtime)"
	case hardware.GPUBackendVulkan:
		if a.GPUBinaryBundled {
			return "Vulkan GPU binary bundled; offload used if a compatible GPU is present (confirmed when the chat host starts)"
		}
		return "Vulkan-capable platform but the GPU binary is NOT deployed (embedder/bin-gpu) — the chat host runs CPU-bound at a large speed penalty; run `roboticus mechanic repair` to fetch and deploy the GPU binary"
	default:
		return "CPU inference (no GPU offload backend on this platform)"
	}
}
