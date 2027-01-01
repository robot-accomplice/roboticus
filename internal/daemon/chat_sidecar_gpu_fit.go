// Code organization: VRAM-aware GPU offload sizing for the chat sidecar, split from chat_sidecar.go.
package daemon

import (
	"strings"

	"roboticus/internal/hardware"
	"roboticus/internal/llm"

	"github.com/rs/zerolog/log"
)

const (
	// gpuVRAMUsableFraction leaves headroom in the measured VRAM for driver/compositor allocations and
	// allocator fragmentation, so a computed fit never consumes the last byte and OOMs.
	gpuVRAMUsableFraction = 0.90
	// gpuComputeReserveBytes reserves VRAM for llama.cpp's compute buffers (scratch for the active
	// batch), which live outside the per-layer weight + KV budget. Conservative fixed reserve.
	gpuComputeReserveBytes = int64(768) << 20
	// kvCacheElemBytes is the per-element KV-cache size (llama.cpp default f16).
	kvCacheElemBytes = int64(2)
)

// resolveChatGpuLayers decides --n-gpu-layers for the chat sidecar. An operator override (knob>0)
// always wins. Otherwise, when the backend actually offloads AND the GPU is a discrete device whose
// VRAM we can measure AND the model does not fully fit, it returns a CONSERVATIVE partial-offload count
// sized to fit weights + KV cache + reserve within VRAM. Every other case (unified-memory Metal,
// unprobeable VRAM, unreadable GGUF, or a model that fully fits) keeps the existing full-offload/CPU
// default. This is the framework owning the sidecar's optimal offload for the model+hardware, instead
// of naively offloading all layers (which OOMs a large model on a small discrete GPU) or forcing the
// operator to hand-tune gpu_layers.
func resolveChatGpuLayers(knob int, a hardware.Assessment, modelBytes int64, ggufPath string, ctxSize int, extraArgs []string) int {
	if knob > 0 {
		return knob
	}
	base := resolveGpuLayers(0, a.GPU, a.GPUBinaryBundled)
	if base == 0 {
		return 0 // this backend does not offload; nothing to fit
	}
	// When the operator configures MoE expert CPU offload in extra_args (-ot/--override-tensor,
	// --n-cpu-moe/-ncmoe, --cpu-moe), whole-layer VRAM fitting overestimates per-layer GPU memory
	// because expert weights already live in RAM. Offload all non-expert layers to GPU instead.
	if hasMoEExpertOffloadExtraArg(extraArgs) {
		log.Info().Int("gpu_layers", base).
			Msg("chat host: skipping whole-layer VRAM partial fit because extra_args configures MoE expert offload")
		return base
	}
	vram := hardware.DetectGPUVRAM()
	if !vram.Ok || vram.FreeBytes == 0 {
		return base // unified memory (Metal) or an unprobeable discrete GPU: keep the full-offload default
	}
	shape := llm.ReadGGUFModelShape(ggufPath)
	fit := fitGPULayers(modelBytes, shape, ctxSize, vram.FreeBytes)
	if fit < 0 || fit >= shape.BlockCount {
		return base // could not compute a fit, or the whole model fits: offload all
	}
	log.Info().
		Int("gpu_layers_fit", fit).Int("model_layers", shape.BlockCount).
		Int64("model_bytes", modelBytes).Uint64("vram_free_bytes", vram.FreeBytes).Int("ctx_size", ctxSize).
		Msg("chat host: sized a VRAM-fitting partial GPU offload (auto); override with models.local_chat_host.gpu_layers")
	return fit
}

// fitGPULayers computes how many transformer layers to offload so weights + KV cache + a compute
// reserve fit within vramBytes. The invariant is NEVER OOM: it rounds down, reserves headroom, and
// over-attributes non-layer weight to each layer (modelBytes/BlockCount includes embeddings/output),
// preferring a few slower CPU layers over a crash. Returns -1 when no fit can be computed (the caller
// keeps its default), 0 when nothing fits, else the offload count in [1, BlockCount] (== BlockCount
// means the whole model fits).
func fitGPULayers(modelBytes int64, shape llm.GGUFModelShape, ctxSize int, vramBytes uint64) int {
	if !shape.Ok || shape.BlockCount <= 0 || modelBytes <= 0 || vramBytes == 0 {
		return -1
	}
	usable := int64(float64(vramBytes)*gpuVRAMUsableFraction) - gpuComputeReserveBytes
	if usable <= 0 {
		return 0
	}
	perLayer := modelBytes/int64(shape.BlockCount) + kvBytesPerLayer(shape, ctxSize)
	if perLayer <= 0 {
		return shape.BlockCount
	}
	layers := int(usable / perLayer)
	if layers < 0 {
		layers = 0
	}
	if layers > shape.BlockCount {
		layers = shape.BlockCount
	}
	return layers
}

// kvBytesPerLayer estimates the KV-cache VRAM one offloaded layer consumes for the full context: K and
// V, each ctxSize tokens x the KV embedding dim, at kvCacheElemBytes. The KV dim is GQA-aware
// (headDim * headCountKV); it falls back to the full embedding length (an MHA upper bound) when the
// attention dims are absent, staying on the conservative side.
func kvBytesPerLayer(shape llm.GGUFModelShape, ctxSize int) int64 {
	if ctxSize <= 0 {
		return 0
	}
	nEmbdKV := shape.EmbeddingLen
	if shape.HeadCount > 0 && shape.HeadCountKV > 0 && shape.EmbeddingLen > 0 {
		headDim := shape.EmbeddingLen / shape.HeadCount
		nEmbdKV = headDim * shape.HeadCountKV
	}
	if nEmbdKV <= 0 {
		return 0
	}
	return int64(2) * int64(ctxSize) * int64(nEmbdKV) * kvCacheElemBytes
}

// hasMoEExpertOffloadExtraArg reports whether extraArgs passes a llama-server MoE expert CPU
// offload or tensor-override flag (-ot, --override-tensor, --n-cpu-moe, -ncmoe, --cpu-moe).
func hasMoEExpertOffloadExtraArg(extraArgs []string) bool {
	for _, raw := range extraArgs {
		arg := strings.TrimSpace(raw)
		if arg == "" {
			continue
		}
		if arg == "-ot" || arg == "--override-tensor" ||
			arg == "--n-cpu-moe" || arg == "-ncmoe" || arg == "--cpu-moe" ||
			strings.HasPrefix(arg, "-ot=") ||
			strings.HasPrefix(arg, "--override-tensor=") ||
			strings.HasPrefix(arg, "--n-cpu-moe=") ||
			strings.HasPrefix(arg, "-ncmoe=") {
			return true
		}
	}
	return false
}
