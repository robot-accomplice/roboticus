package admin

import (
	"context"
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
)

// runMechanicHardwareAssessment reports the host hardware assessment (RAM, CPU, GPU)
// and the hardware-recommended local chat model — the same internal/hardware.Detect
// that install uses, so the mechanic and install agree on "what can this machine
// run?". It is informational (no repair); the recommendation lets an operator see at a
// glance whether the box can run a larger local model than the one configured.
func runMechanicHardwareAssessment(ctx context.Context, cfg core.Config, report map[string]any, jsonOut bool) {
	a := hardware.Detect(ctx, &cfg)
	ramGB := float64(a.TotalRAMBytes) / (1 << 30)
	report["hardware"] = map[string]any{
		"ram_gb":             ramGB,
		"physical_cores":     a.PhysicalCores,
		"usable_cores":       a.UsableCores,
		"gpu_backend":        string(a.GPU),
		"gpu_binary_bundled": a.GPUBinaryBundled,
		"recommended_model":  a.RecommendedChatModel.ID,
	}
	if jsonOut {
		return
	}
	printMechanicSection("Hardware assessment")
	printMechanicAction(mechanicRepairAction{Name: "memory", Status: "healthy", Detail: fmt.Sprintf("%.1f GB total RAM", ramGB)})
	printMechanicAction(mechanicRepairAction{Name: "cpu", Status: "healthy", Detail: fmt.Sprintf("%d physical cores (%d usable)", a.PhysicalCores, a.UsableCores)})
	printMechanicAction(mechanicRepairAction{Name: "gpu", Status: "healthy", Detail: mechanicGPUDetail(a)})
	printMechanicAction(mechanicRepairAction{Name: "recommended_chat_model", Status: "healthy", Detail: a.RecommendedChatModel.Label})
}

// mechanicGPUDetail renders the GPU backend honestly: Metal is confirmed on macOS;
// Vulkan is the platform backend used IF a compatible GPU is present (confirmed when
// the chat host starts, via its functional probe), with the binary's presence reported
// separately; otherwise CPU inference. It never reports a bare "GPU present" — usable
// GPU is the runtime probe's call, not a static assessment's.
func mechanicGPUDetail(a hardware.Assessment) string {
	switch a.GPU {
	case hardware.GPUBackendMetal:
		return "Metal GPU acceleration (built into the bundled runtime)"
	case hardware.GPUBackendVulkan:
		if a.GPUBinaryBundled {
			return "Vulkan GPU binary bundled; offload used if a compatible GPU is present (confirmed when the chat host starts)"
		}
		return "Vulkan-capable platform; GPU binary not provisioned yet (it installs with the embedder runtime)"
	default:
		return "CPU inference (no GPU offload backend on this platform)"
	}
}
