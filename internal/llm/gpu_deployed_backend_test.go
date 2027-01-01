package llm

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// #13/C1: DeployedGPUBackend drives the a-la-carte provisioning decision. It must report the
// recorded backend marker, treat a legacy pre-marker binary as Vulkan (the only backend that was
// ever BUNDLED), and report none when bin-gpu is empty — so an upgraded install still carrying
// bundled Vulkan on an NVIDIA host is seen as "Vulkan deployed" and correctly replaced by CUDA.
func TestDeployedGPUBackend(t *testing.T) {
	newCfg := func(t *testing.T) (*core.Config, string) {
		dir := t.TempDir()
		cfg := &core.Config{}
		cfg.Database.Path = filepath.Join(dir, "state.db")
		binDir := ChatSidecarGPUBinaryDir(cfg)
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		return cfg, binDir
	}
	server := gpuServerBinaryName()

	// No binary deployed -> none.
	cfg, _ := newCfg(t)
	if b, ok := DeployedGPUBackend(cfg); ok {
		t.Errorf("empty bin-gpu must report no deployed backend, got %q", b)
	}

	// Legacy bundled binary, NO marker -> Vulkan (the only backend ever bundled).
	cfg, binDir := newCfg(t)
	if err := os.WriteFile(filepath.Join(binDir, server), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if b, ok := DeployedGPUBackend(cfg); !ok || b != GPUBackendIDVulkan {
		t.Errorf("pre-marker binary must be treated as Vulkan, got (%q, %v)", b, ok)
	}

	// Binary + marker -> the marked backend.
	cfg, binDir = newCfg(t)
	if err := os.WriteFile(filepath.Join(binDir, server), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, gpuBackendMarkerName), []byte("cuda\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, ok := DeployedGPUBackend(cfg); !ok || b != GPUBackendIDCUDA {
		t.Errorf("marked binary must report its backend, got (%q, %v)", b, ok)
	}
}
