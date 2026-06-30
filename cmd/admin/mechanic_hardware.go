package admin

import (
	"context"
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/hardware"
)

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
		return "Vulkan-capable platform but the GPU binary is NOT deployed (embedder/bin-gpu) — the chat host runs CPU-bound at a large speed penalty; re-run the installer to deploy the GPU binary"
	default:
		return "CPU inference (no GPU offload backend on this platform)"
	}
}
