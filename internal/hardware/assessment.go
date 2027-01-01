package hardware

import (
	"context"
	"runtime"

	"roboticus/internal/core"
	hostsampler "roboticus/internal/hostresources/sampler"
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
	// GPUVendor is the detected GPU silicon vendor (NVIDIA/AMD/Intel/Unknown); with GPU it
	// drives the throughput-aware model pick — a discrete CUDA/ROCm GPU runs large models
	// fast, an integrated/Metal/CPU backend does not (BackendThroughputFraction).
	GPUVendor GPUVendor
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
	ram := hostsampler.Sample(ctx).MemoryTotalBytes
	gpu, bundled := classifyGPU(llm.ChatSidecarGPUBinaryPath(cfg))
	vendor := DetectGPUVendor()
	return Assessment{
		TotalRAMBytes:    ram,
		PhysicalCores:    PhysicalCores(),
		UsableCores:      UsableCPUs(),
		GPU:              gpu,
		GPUBinaryBundled: bundled,
		GPUVendor:        vendor,
		// Speed-aware: a model that FITS RAM is only recommended if this backend can run it at
		// interactive speed. RAM alone over-picked the 7B on an M4-base (Metal, prefill-bound).
		RecommendedChatModel: llm.SelectChatModelContendedThroughput(ram, llm.HostProfileShared, BackendThroughputFraction(gpu, vendor)),
	}
}

// BackendThroughputFraction reports the fraction of a machine's RAM budget the model auto-pick
// may use, discounted by how fast this inference backend actually runs — the throughput signal
// the RAM tier lacks. A model that fits RAM is only auto-selected when the backend can run it at
// interactive speed. Cross-platform measurement (2026-07-08): a discrete GPU (NVIDIA CUDA, RTX
// 3080) runs the 7B at ~5-9s/turn -> 1.0 (RAM is the constraint); an M4-base (Apple Metal, 16GB)
// runs the SAME 7B at ~50s/turn (deadline-failing) but Phi-3.5-mini at ~22s -> 0.5 (16GB resolves
// to the 8GB Phi tier; a larger model then requires more RAM, a proxy for a faster Apple chip);
// CPU is slowest. Discrete AMD (ROCm) is treated like NVIDIA; Intel/Unknown fall to the
// integrated fraction (conservative — a wrong guess only under-picks, never selects an unusably
// slow model). This is the shippable core of the whichllm speed-aware selection.
func BackendThroughputFraction(backend GPUBackend, vendor GPUVendor) float64 {
	switch {
	case vendor == GPUVendorNVIDIA || vendor == GPUVendorAMD:
		return 1.0
	case backend == GPUBackendMetal || backend == GPUBackendVulkan:
		return 0.5
	default: // GPUBackendCPU — slowest; floor-leaning (larger tiers are unusable on CPU)
		return 0.2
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
