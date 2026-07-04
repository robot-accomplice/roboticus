package admin

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

// The mechanic GPU line must be HONEST: Metal is confirmed; Vulkan is conditional on a
// compatible GPU being present (the runtime probe confirms it), and an un-provisioned
// binary says so. It must never render a bare "GPU present" promise from a static
// assessment. This is the same no-over-promise contract the install copy holds.
func TestMechanicGPUDetail_Honest(t *testing.T) {
	if d := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendMetal}); !strings.Contains(d, "Metal") {
		t.Errorf("Metal detail must mention Metal: %q", d)
	}
	bundled := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendVulkan, GPUBinaryBundled: true})
	if !strings.Contains(bundled, "if a compatible GPU is present") {
		t.Errorf("bundled Vulkan must be conditional, not a promise: %q", bundled)
	}
	notYet := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendVulkan, GPUBinaryBundled: false})
	if !strings.Contains(notYet, "NOT deployed") || !strings.Contains(notYet, "mechanic repair") {
		t.Errorf("un-provisioned Vulkan must surface the gap + the repair remedy (CPU-bound, run mechanic repair): %q", notYet)
	}
	// And it must be flagged needs_manual_action (not healthy) so the gap surfaces.
	if s := mechanicGPUStatus(hardware.Assessment{GPU: hardware.GPUBackendVulkan, GPUBinaryBundled: false}); s != "needs_manual_action" {
		t.Errorf("Vulkan-capable + binary-absent must flag needs_manual_action; got %q", s)
	}
	if s := mechanicGPUStatus(hardware.Assessment{GPU: hardware.GPUBackendVulkan, GPUBinaryBundled: true}); s != "healthy" {
		t.Errorf("Vulkan with the GPU binary bundled is healthy; got %q", s)
	}
	if d := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendCPU}); !strings.Contains(d, "CPU") {
		t.Errorf("CPU detail must mention CPU: %q", d)
	}
}

// repairGPUBinary must never fetch or error on a platform with no separate GPU
// binary (macOS = Metal in the CPU binary; CPU-only elsewhere): it reports "skipped"
// deterministically. On such hosts it also must not hang on a network call — the
// provisionable guard short-circuits before any fetch.
func TestRepairGPUBinary_SkipsWhenNoPlatformBinary(t *testing.T) {
	if llm.GPUBinaryProvisionable() {
		t.Skip("platform has a fetchable GPU binary; the skip path is not exercised here")
	}
	act := repairGPUBinary(context.Background(), core.Config{})
	if act.Status != "skipped" {
		t.Errorf("no-GPU-binary platform must report skipped, got %q (%s)", act.Status, act.Detail)
	}
}

// The mechanic owns the host-adaptive chat tuning report: it must surface the derived
// context window and flash-attn state AND distinguish host-derived ("auto") from
// operator-pinned ("override"), so an operator can tell what the host chose vs what
// they fixed. A report that hid the source would let a stale override masquerade as
// the host's own derivation.
func TestMechanicChatTuningDetail_ShowsDerivedAndSource(t *testing.T) {
	auto := mechanicChatTuningDetail(daemon.ChatHostTuning{CtxSize: 8192, FlashAttn: false})
	if !strings.Contains(auto, "8192") || !strings.Contains(auto, "ctx-size 8192 (auto)") {
		t.Errorf("auto tuning must show the derived ctx-size as auto: %q", auto)
	}
	if !strings.Contains(auto, "flash-attn off (auto)") {
		t.Errorf("auto fail-safe-off flash-attn must read off/auto: %q", auto)
	}
	override := mechanicChatTuningDetail(daemon.ChatHostTuning{
		CtxSize: 32768, CtxSizeOverride: true, FlashAttn: true, FlashAttnOverride: true,
	})
	if !strings.Contains(override, "ctx-size 32768 (override)") {
		t.Errorf("operator-pinned ctx-size must read override: %q", override)
	}
	if !strings.Contains(override, "flash-attn on (override)") {
		t.Errorf("operator-pinned flash-attn must read on/override: %q", override)
	}
}
