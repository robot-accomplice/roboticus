package hardware

import (
	"context"
	"runtime"

	"roboticus/internal/core"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
)

// GPUBackend names the chat-host GPU-offload backend a machine can use.
type GPUBackend string

const (
	// GPUBackendMetal: macOS, where Metal is built into the bundled CPU binary (no
	// separate GPU binary) and is always available.
	GPUBackendMetal GPUBackend = "metal"
	// GPUBackendVulkan: Linux/Windows, whose cross-vendor backend is Vulkan. This is a
	// platform CAPABILITY, not a confirmed device: a usable GPU is only CONFIRMED at
	// runtime by the chat sidecar's functional probe (the bundled binary tries Vulkan
	// and falls back to CPU), so the assessment surfaces it as "if a compatible GPU is
	// present", never as a promise. GPUBinaryBundled separately reports whether that
	// binary is present yet (it provisions with the embedder runtime).
	GPUBackendVulkan GPUBackend = "vulkan"
	// GPUBackendCPU: a platform with no GPU offload backend -> CPU inference.
	GPUBackendCPU GPUBackend = "cpu"
)

// Assessment is the single answer to "what can this machine run?" -- the host
// resources plus the recommended local chat model. install, the mechanic, and runtime
// paths read it instead of each re-deriving RAM/CPU/GPU + model choice, so they all
// agree. It is a snapshot of capability, not a promise: for Vulkan the bundled binary
// is present but a usable device is only confirmed by the runtime functional probe.
type Assessment struct {
	TotalRAMBytes uint64
	PhysicalCores int
	UsableCores   int
	// GPU is the chat-host offload backend this machine CAN use; GPUBinaryBundled
	// records whether a separate GPU (Vulkan) binary was shipped for this platform.
	GPU              GPUBackend
	GPUBinaryBundled bool
	// RecommendedChatModel is the largest catalog model that fits this host's RAM with
	// shared-host contention headroom (the conservative profile the runtime nudge
	// uses), so the suggestion is one the box can actually run well, not just hold. It
	// always resolves -- a low/zero-RAM probe degrades to the floor model.
	RecommendedChatModel llm.ChatModel
}

// Detect probes the host (RAM via hostresources, CPU via this package, GPU backend via
// the bundled binary + platform) and resolves the recommended chat model. It never
// fails: an unreadable probe degrades to a conservative value (RAM 0 -> the floor
// model), so install and the mechanic always get an answer.
func Detect(ctx context.Context, cfg *core.Config) Assessment {
	ram := hostresources.Sample(ctx).MemoryTotalBytes
	gpu, bundled := classifyGPU(llm.ChatSidecarGPUBinaryPath(cfg))
	return Assessment{
		TotalRAMBytes:        ram,
		PhysicalCores:        PhysicalCores(),
		UsableCores:          UsableCPUs(),
		GPU:                  gpu,
		GPUBinaryBundled:     bundled,
		RecommendedChatModel: llm.SelectChatModelContended(ram, llm.HostProfileShared),
	}
}

// classifyGPU maps the PLATFORM (and whether the GPU binary is bundled yet) to the
// chat-host offload backend. macOS is Metal (built into the CPU binary, always
// available -- there is no separate GPU binary to bundle). Linux/Windows is Vulkan,
// the platform's cross-vendor backend; whether a USABLE device exists is confirmed at
// runtime by the functional probe, so this is a capability, not a promise. The second
// return reports whether the GPU binary is present yet (it provisions with the
// embedder runtime, so it can be absent at install time on a Vulkan-capable platform).
// Other platforms are CPU-only. It is platform-based, not file-based, so a Vulkan box
// whose binary has not provisioned yet is not mis-reported as CPU.
func classifyGPU(gpuBinaryPath string) (GPUBackend, bool) {
	bundled := gpuBinaryPath != ""
	switch runtime.GOOS {
	case "darwin":
		return GPUBackendMetal, false
	case "linux", "windows":
		return GPUBackendVulkan, bundled
	default:
		return GPUBackendCPU, false
	}
}
