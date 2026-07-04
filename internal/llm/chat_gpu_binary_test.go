package llm

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
)

// TestChatSidecarGPUBinaryPath encodes the broad-GPU selection contract: the chat sidecar must
// only ATTEMPT the cross-vendor Vulkan binary when the release actually bundled one into
// embedder/bin-gpu. On a platform without a bundled GPU binary (macOS, where Metal is in the CPU
// binary, and any build that shipped no Vulkan asset) it must return "" so the launcher goes
// straight to the CPU/Metal binary -- otherwise every no-GPU box would pay a spurious GPU launch +
// probe-window fallback on every boot. Presence of the bundled binary is the necessary precondition
// for an attempt; the functional probe (start + serve) then decides usability at runtime.
func TestChatSidecarGPUBinaryPath(t *testing.T) {
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "state.db")

	// Not bundled -> no GPU attempt.
	if got := ChatSidecarGPUBinaryPath(cfg); got != "" {
		t.Fatalf("expected empty path when no GPU binary is bundled, got %q", got)
	}

	name := "llama-server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	gpuDir := filepath.Join(core.InstanceDir(cfg), "embedder", "bin-gpu")
	if err := os.MkdirAll(gpuDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(gpuDir, name)
	if err := os.WriteFile(want, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Bundled -> the GPU binary path, instance-local alongside the CPU bin/ binary.
	if got := ChatSidecarGPUBinaryPath(cfg); got != want {
		t.Fatalf("expected bundled GPU binary path %q, got %q", want, got)
	}
}
