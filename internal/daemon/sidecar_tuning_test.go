package daemon

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
)

// Why these tests matter: the chat sidecar's --ctx-size and --flash-attn are now
// host-adaptive. The ctx window must SCALE with RAM (a small host must shrink the
// KV-cache footprint or the sidecar OOM-dies), must RESPECT an explicit operator
// override, and must never exceed the safe ceiling (an oversized window on a 14B
// model OOMs the bundled-default 16 GiB host). flash-attn must be enabled ONLY where
// the bundled binary supports it (Metal) and be fail-safe OFF when unknown, because
// --flash-attn on an unsupported backend can fail the sidecar's launch outright.

const gib = 1 << 30

func TestDeriveChatCtxSize_ScalesWithRAM(t *testing.T) {
	// A mid-RAM host gets a window BELOW the ceiling, proving the value tracks RAM
	// rather than always returning the old fixed default.
	got := deriveChatCtxSize(0, 8*gib)
	if got <= chatCtxFloor || got >= chatCtxCeiling {
		t.Fatalf("8 GiB host: want a scaled window strictly between floor (%d) and ceiling (%d), got %d",
			chatCtxFloor, chatCtxCeiling, got)
	}
	if got%core.LocalChatHostCtxStep != 0 {
		t.Fatalf("derived window %d is not a multiple of the KV-cache step %d", got, core.LocalChatHostCtxStep)
	}
	// Monotonic: more RAM never yields a smaller window.
	if more := deriveChatCtxSize(0, 12*gib); more < got {
		t.Fatalf("12 GiB window (%d) must be >= 8 GiB window (%d)", more, got)
	}
}

func TestDeriveChatCtxSize_CapsAtCeiling(t *testing.T) {
	// An ample-RAM host caps at the safe ceiling, never above it.
	if got := deriveChatCtxSize(0, 64*gib); got != chatCtxCeiling {
		t.Fatalf("ample-RAM host: want ceiling %d, got %d", chatCtxCeiling, got)
	}
	if got := deriveChatCtxSize(0, 16*gib); got != chatCtxCeiling {
		t.Fatalf("reference-RAM host: want ceiling %d, got %d", chatCtxCeiling, got)
	}
}

func TestDeriveChatCtxSize_FloorsOnTightOrUnknownRAM(t *testing.T) {
	// A RAM-tight host shrinks to the floor (not below — a tiny window 400s every turn).
	if got := deriveChatCtxSize(0, 1*gib); got != chatCtxFloor {
		t.Fatalf("1 GiB host: want floor %d, got %d", chatCtxFloor, got)
	}
	// A zero/unknown RAM probe degrades to the floor, never an oversized window.
	if got := deriveChatCtxSize(0, 0); got != chatCtxFloor {
		t.Fatalf("unknown RAM: want floor %d (conservative), got %d", chatCtxFloor, got)
	}
}

func TestDeriveChatCtxSize_OperatorOverrideWins(t *testing.T) {
	// An explicit knob is honored verbatim regardless of RAM — even above the
	// auto-ceiling (the operator owns their host) and on a tiny host.
	if got := deriveChatCtxSize(32768, 1*gib); got != 32768 {
		t.Fatalf("explicit ctx_size must win: want 32768, got %d", got)
	}
	if got := deriveChatCtxSize(2048, 64*gib); got != 2048 {
		t.Fatalf("explicit ctx_size must win even below the floor: want 2048, got %d", got)
	}
}

func TestResolveFlashAttn_AutoOnlyOnMetal(t *testing.T) {
	tBool := true
	fBool := false
	cases := []struct {
		name string
		knob *bool
		gpu  hardware.GPUBackend
		want bool
	}{
		{"auto/metal -> on", nil, hardware.GPUBackendMetal, true},
		{"auto/vulkan -> off (fail-safe)", nil, hardware.GPUBackendVulkan, false},
		{"auto/cpu -> off (fail-safe)", nil, hardware.GPUBackendCPU, false},
		{"override on beats fail-safe off", &tBool, hardware.GPUBackendCPU, true},
		{"override off beats metal default", &fBool, hardware.GPUBackendMetal, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveFlashAttn(c.knob, c.gpu); got != c.want {
				t.Fatalf("resolveFlashAttn(%v, %q) = %v, want %v", c.knob, c.gpu, got, c.want)
			}
		})
	}
}

func TestResolveGpuLayers_AutoFullOffloadWhereItHappens(t *testing.T) {
	cases := []struct {
		name    string
		knob    int
		gpu     hardware.GPUBackend
		bundled bool
		want    int
	}{
		{"auto/metal -> full offload", 0, hardware.GPUBackendMetal, false, fullGPUOffloadLayers},
		{"auto/vulkan + binary -> full offload", 0, hardware.GPUBackendVulkan, true, fullGPUOffloadLayers},
		{"auto/vulkan NO binary -> 0 (CPU binary serves; no GPU flag)", 0, hardware.GPUBackendVulkan, false, 0},
		{"auto/cpu -> 0", 0, hardware.GPUBackendCPU, false, 0},
		{"operator override wins regardless of backend", 24, hardware.GPUBackendCPU, false, 24},
		{"operator override wins over vulkan-no-binary", 24, hardware.GPUBackendVulkan, false, 24},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveGpuLayers(c.knob, c.gpu, c.bundled); got != c.want {
				t.Fatalf("resolveGpuLayers(%d, %q, bundled=%v) = %d, want %d", c.knob, c.gpu, c.bundled, got, c.want)
			}
		})
	}
}
