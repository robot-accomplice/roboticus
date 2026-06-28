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
	// GPUBackendVulkan: off-Mac, where a cross-vendor Vulkan binary is bundled. The
	// binary being present does NOT guarantee a usable device (the libvulkan loader
	// can be missing/broken independent of the GPU); a usable device is CONFIRMED at
	// runtime by the chat sidecar's functional probe, with a graceful CPU fallback.
	GPUBackendVulkan GPUBackend = "vulkan"
	// GPUBackendCPU: no GPU binary bundled for this platform/build -> CPU inference.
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

// classifyGPU maps the bundled GPU-binary path + platform to the offload backend.
// macOS always reports Metal (built into the CPU binary, so there is no separate
// GPU binary to bundle); off-Mac a non-empty path means a cross-vendor Vulkan binary
// was bundled; otherwise the machine is CPU-only. It never claims a usable GPU off-Mac
// from a file-exists check alone -- usability is the runtime probe's job.
func classifyGPU(gpuBinaryPath string) (GPUBackend, bool) {
	if runtime.GOOS == "darwin" {
		return GPUBackendMetal, false
	}
	if gpuBinaryPath != "" {
		return GPUBackendVulkan, true
	}
	return GPUBackendCPU, false
}
