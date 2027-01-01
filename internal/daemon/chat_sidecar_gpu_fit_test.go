package daemon

import (
	"testing"

	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

// qwen14b mirrors the real Qwen2.5-14B GGUF shape (the arrakis RTX 3080 case that motivated this fix).
var qwen14b = llm.GGUFModelShape{BlockCount: 48, EmbeddingLen: 5120, HeadCount: 40, HeadCountKV: 8, Ok: true}

const qwen14bBytes = int64(8988110976)

// usageAt is the estimated VRAM the fit model attributes to offloading `layers` layers (weights + KV),
// excluding the fixed compute reserve. Mirrors fitGPULayers' own accounting so the test can assert the
// never-OOM invariant independently of the return value.
func usageAt(modelBytes int64, shape llm.GGUFModelShape, ctxSize, layers int) int64 {
	perLayer := modelBytes/int64(shape.BlockCount) + kvBytesPerLayer(shape, ctxSize)
	return int64(layers) * perLayer
}

// TestFitGPULayers_NeverOOM is the core safety property: at the returned offload count, weights + KV +
// the compute reserve must fit within the usable VRAM budget, and the count must be MAXIMAL (one more
// layer would exceed it) unless the whole model fits. This is what prevents the naive full-offload OOM.
func TestFitGPULayers_NeverOOM(t *testing.T) {
	var vram uint64 = 8 << 30 // 8 GiB, the RTX 3080 laptop (var, not const, so the *0.90 stays runtime)
	const ctx = 16384
	fit := fitGPULayers(qwen14bBytes, qwen14b, ctx, vram)

	if fit <= 0 || fit >= qwen14b.BlockCount {
		t.Fatalf("14B on 8GiB must be a PARTIAL offload (0 < fit < %d), got %d", qwen14b.BlockCount, fit)
	}
	usableBudget := int64(float64(vram)*gpuVRAMUsableFraction) - gpuComputeReserveBytes
	if used := usageAt(qwen14bBytes, qwen14b, ctx, fit); used > usableBudget {
		t.Errorf("OOM: offloading %d layers uses %d bytes > usable budget %d", fit, used, usableBudget)
	}
	// Maximal: one more layer would not fit.
	if used := usageAt(qwen14bBytes, qwen14b, ctx, fit+1); used <= usableBudget {
		t.Errorf("not maximal: %d layers (%d bytes) would still fit in %d", fit+1, used, usableBudget)
	}
}

func TestFitGPULayers_Semantics(t *testing.T) {
	// A tiny model on a big GPU fully fits -> offload all layers.
	tiny := llm.GGUFModelShape{BlockCount: 28, EmbeddingLen: 1536, HeadCount: 12, HeadCountKV: 2, Ok: true}
	if fit := fitGPULayers(int64(1)<<30, tiny, 8192, uint64(24)<<30); fit != tiny.BlockCount {
		t.Errorf("tiny model on 24GiB must fully fit (%d), got %d", tiny.BlockCount, fit)
	}
	// The 14B cannot fit on a 4GiB GPU -> a small (possibly zero) partial offload, never the full set.
	if fit := fitGPULayers(qwen14bBytes, qwen14b, 16384, uint64(4)<<30); fit >= qwen14b.BlockCount {
		t.Errorf("14B on 4GiB must not offload all layers, got %d", fit)
	}
	// More VRAM -> at least as many layers (monotonic).
	small := fitGPULayers(qwen14bBytes, qwen14b, 16384, uint64(8)<<30)
	big := fitGPULayers(qwen14bBytes, qwen14b, 16384, uint64(12)<<30)
	if big < small {
		t.Errorf("more VRAM must not reduce offload: 8GiB->%d, 12GiB->%d", small, big)
	}
	// Larger context -> more KV pressure -> no more layers than a small context.
	wideCtx := fitGPULayers(qwen14bBytes, qwen14b, 32768, uint64(8)<<30)
	narrowCtx := fitGPULayers(qwen14bBytes, qwen14b, 8192, uint64(8)<<30)
	if wideCtx > narrowCtx {
		t.Errorf("a larger context must not increase offload: 32k->%d, 8k->%d", wideCtx, narrowCtx)
	}
	// Unreadable shape -> -1 (caller keeps its default), no fit invented.
	if fit := fitGPULayers(qwen14bBytes, llm.GGUFModelShape{}, 16384, uint64(8)<<30); fit != -1 {
		t.Errorf("an unreadable GGUF shape must yield -1, got %d", fit)
	}
}

func TestHasMoEExpertOffloadExtraArg(t *testing.T) {
	yes := [][]string{
		{"-ot", ".ffn_.*_exps.=CPU"},
		{"--override-tensor", ".ffn_.*_exps.=CPU"},
		{"--override-tensor=.ffn_.*_exps.=CPU"},
		{"-ot=.ffn_.*_exps.=CPU"},
		{"--n-cpu-moe", "12"},
		{"--n-cpu-moe=12"},
		{"-ncmoe", "8"},
		{"--cpu-moe"},
	}
	for _, args := range yes {
		if !hasMoEExpertOffloadExtraArg(args) {
			t.Errorf("hasMoEExpertOffloadExtraArg(%v) = false, want true", args)
		}
	}
	no := [][]string{
		nil,
		{},
		{"--cache-type-k", "q8_0"},
		{"--no-mmap"},
	}
	for _, args := range no {
		if hasMoEExpertOffloadExtraArg(args) {
			t.Errorf("hasMoEExpertOffloadExtraArg(%v) = true, want false", args)
		}
	}
}

func TestResolveChatGpuLayers_SkipsPartialCapWhenMoEOffloadConfigured(t *testing.T) {
	a := hardware.Assessment{
		GPU:              hardware.GPUBackendVulkan,
		GPUBinaryBundled: true,
	}
	got := resolveChatGpuLayers(0, a, 18<<30, "", 16384, []string{"-ot", ".ffn_.*_exps.=CPU"})
	if got != fullGPUOffloadLayers {
		t.Fatalf("resolveChatGpuLayers with -ot expert offload = %d, want %d (full non-expert offload)", got, fullGPUOffloadLayers)
	}
	// Explicit operator gpu_layers still wins even with -ot present.
	if pinned := resolveChatGpuLayers(24, a, 18<<30, "", 16384, []string{"-ot", ".ffn_.*_exps.=CPU"}); pinned != 24 {
		t.Fatalf("explicit gpu_layers must win, got %d, want 24", pinned)
	}
}
