package hardware

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
)

// classifyGPU must be HONEST per platform: macOS is always Metal (built into the CPU
// binary), off-Mac is Vulkan ONLY when a binary was actually bundled, else CPU -- it
// must never claim a usable GPU from a path alone (that's the runtime probe's job).
// This is the contract that keeps the assessment from over-promising GPU offload.
func TestClassifyGPU(t *testing.T) {
	if runtime.GOOS == "darwin" {
		if gpu, bundled := classifyGPU("/x/bin-gpu/llama-server"); gpu != GPUBackendMetal || bundled {
			t.Fatalf("darwin must be Metal (not a separate bundled binary), got %s bundled=%v", gpu, bundled)
		}
		if gpu, _ := classifyGPU(""); gpu != GPUBackendMetal {
			t.Fatalf("darwin must be Metal even with no bundled path, got %s", gpu)
		}
		return
	}
	if gpu, bundled := classifyGPU("/x/bin-gpu/llama-server"); gpu != GPUBackendVulkan || !bundled {
		t.Fatalf("off-Mac with a bundled binary must be Vulkan (bundled), got %s bundled=%v", gpu, bundled)
	}
	if gpu, bundled := classifyGPU(""); gpu != GPUBackendCPU || bundled {
		t.Fatalf("off-Mac with no bundled binary must be CPU (not bundled), got %s bundled=%v", gpu, bundled)
	}
}

// Detect must ALWAYS return a usable assessment: cores within host bounds, a backend
// from the known set, and a recommendation that never comes back empty (the floor
// model on a low/zero-RAM probe) -- install/mechanic depend on a non-empty answer.
func TestDetectInvariants(t *testing.T) {
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "state.db")
	a := Detect(context.Background(), cfg)

	if a.PhysicalCores < 1 || a.PhysicalCores > runtime.NumCPU() {
		t.Errorf("PhysicalCores=%d out of [1,%d]", a.PhysicalCores, runtime.NumCPU())
	}
	if a.UsableCores < 1 || a.UsableCores > runtime.NumCPU() {
		t.Errorf("UsableCores=%d out of [1,%d]", a.UsableCores, runtime.NumCPU())
	}
	if a.RecommendedChatModel.ID == "" {
		t.Error("RecommendedChatModel must always resolve (floor on low/zero RAM)")
	}
	switch a.GPU {
	case GPUBackendMetal, GPUBackendVulkan, GPUBackendCPU:
	default:
		t.Errorf("GPU backend %q is not a known value", a.GPU)
	}
	// A test instance bundles no GPU binary, so off-Mac must classify CPU and macOS Metal.
	if runtime.GOOS == "darwin" && a.GPU != GPUBackendMetal {
		t.Errorf("darwin assessment must be Metal, got %s", a.GPU)
	}
	if runtime.GOOS != "darwin" && a.GPU != GPUBackendCPU {
		t.Errorf("off-Mac test instance (no bundled GPU binary) must be CPU, got %s", a.GPU)
	}
}
