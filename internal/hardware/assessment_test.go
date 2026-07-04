package hardware

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
)

// classifyGPU is a PLATFORM-CAPABILITY map, kept honest: macOS is always Metal; a
// Vulkan platform (Linux/Windows) reports Vulkan whether or not the binary has
// provisioned yet (bundled tracks the binary's presence, NOT the backend), so a
// Vulkan box is never mis-reported as CPU just because install hasn't fetched the
// binary; and `bundled` never inflates into a usable-GPU claim (that's the runtime
// probe's job). This is the contract install + mechanic display copy relies on.
func TestClassifyGPU(t *testing.T) {
	switch runtime.GOOS {
	case "darwin":
		if gpu, bundled := classifyGPU("/x/bin-gpu/llama-server"); gpu != GPUBackendMetal || bundled {
			t.Fatalf("darwin must be Metal (no separate bundled binary), got %s bundled=%v", gpu, bundled)
		}
		if gpu, _ := classifyGPU(""); gpu != GPUBackendMetal {
			t.Fatalf("darwin must be Metal even with no path, got %s", gpu)
		}
	case "linux", "windows":
		if gpu, bundled := classifyGPU("/x/bin-gpu/llama-server"); gpu != GPUBackendVulkan || !bundled {
			t.Fatalf("%s with the binary present must be Vulkan+bundled, got %s bundled=%v", runtime.GOOS, gpu, bundled)
		}
		if gpu, bundled := classifyGPU(""); gpu != GPUBackendVulkan || bundled {
			t.Fatalf("%s with the binary not provisioned yet must still be Vulkan-capable (not bundled), got %s bundled=%v", runtime.GOOS, gpu, bundled)
		}
	default:
		if gpu, _ := classifyGPU(""); gpu != GPUBackendCPU {
			t.Fatalf("%s has no GPU backend, must be CPU, got %s", runtime.GOOS, gpu)
		}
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
	// Backend follows the platform; a test instance bundles no GPU binary, so the
	// Vulkan-capable platforms still report Vulkan (capability) but not bundled.
	switch runtime.GOOS {
	case "darwin":
		if a.GPU != GPUBackendMetal {
			t.Errorf("darwin assessment must be Metal, got %s", a.GPU)
		}
	case "linux", "windows":
		if a.GPU != GPUBackendVulkan {
			t.Errorf("%s assessment must be Vulkan-capable, got %s", runtime.GOOS, a.GPU)
		}
		if a.GPUBinaryBundled {
			t.Error("a test instance must not have a bundled GPU binary")
		}
	}
}
